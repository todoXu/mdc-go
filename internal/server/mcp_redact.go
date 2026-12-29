package server

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

const mcpRedacted = "<redacted>"

var (
	mcpBearerPattern      = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{6,}`)
	mcpSecretParamPattern = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])((?:access[_-]?)?token|password|passwd|pwd|secret|api[_-]?key|cookie|cookies|authorization|credential)=("[^"]*"|'[^']*'|[^\s&]+)`)
	mcpURLUserInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^/\s:@]+:)([^@\s/]+)(@)`)
)

// mcpSecretKey 判断一个字段名是否属于密钥类字段。
func mcpSecretKey(key string) bool {
	k := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "-", "_"))
	if k == "" {
		return false
	}
	if strings.HasSuffix(k, "key") {
		return true
	}
	for _, part := range []string{"token", "password", "passwd", "secret", "cookie", "authorization", "credential"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

// mcpSecretValues 收集当前配置和数据源配置中的密钥值，供日志和工具输出做精确替换。
func (s *Server) mcpSecretValues() []string {
	s.mu.RLock()
	configs := make([]json.RawMessage, 0, len(s.configs))
	for _, raw := range s.configs {
		configs = append(configs, append(json.RawMessage(nil), raw...))
	}
	providers := make([]json.RawMessage, 0, len(s.providerConfigs))
	for _, cfg := range s.providerConfigs {
		if raw, err := json.Marshal(cfg); err == nil {
			providers = append(providers, raw)
		}
	}
	s.mu.RUnlock()

	seen := map[string]bool{}
	values := []string{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if len(value) < 6 || seen[value] {
			return
		}
		seen[value] = true
		values = append(values, value)
	}
	walk := func(raw json.RawMessage) {
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return
		}
		var visit func(key string, v any, secret bool)
		visit = func(key string, v any, secret bool) {
			if key != "" && mcpSecretKey(key) {
				secret = true
			}
			switch t := v.(type) {
			case string:
				if secret {
					add(t)
				}
			case []any:
				for _, child := range t {
					visit("", child, secret)
				}
			case map[string]any:
				for k, child := range t {
					visit(k, child, secret)
				}
			}
		}
		visit("", value, false)
	}
	for _, raw := range configs {
		walk(raw)
	}
	for _, raw := range providers {
		walk(raw)
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	return values
}

func (s *Server) mcpRedactText(text string, secrets []string) string {
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			text = strings.ReplaceAll(text, secret, mcpRedacted)
		}
	}
	text = mcpBearerPattern.ReplaceAllString(text, "Bearer "+mcpRedacted)
	text = mcpSecretParamPattern.ReplaceAllString(text, "${1}${2}="+mcpRedacted)
	text = mcpURLUserInfoPattern.ReplaceAllString(text, "${1}"+mcpRedacted+"${3}")
	return text
}

// mcpRedact 对 JSON 结构做脱敏：密钥字段直接替换为占位符，其他字符串替换已知密钥和常见凭证格式。
func (s *Server) mcpRedact(value any, secrets []string) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			if mcpSecretKey(key) {
				if text, ok := child.(string); ok && text == "" {
					out[key] = ""
				} else if child == nil {
					out[key] = nil
				} else {
					out[key] = mcpRedacted
				}
				continue
			}
			out[key] = s.mcpRedact(child, secrets)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(v))
		for key, child := range v {
			if mcpSecretKey(key) {
				if child == "" {
					out[key] = ""
				} else {
					out[key] = mcpRedacted
				}
				continue
			}
			out[key] = s.mcpRedactText(child, secrets)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = s.mcpRedact(child, secrets)
		}
		return out
	case []string:
		out := make([]string, len(v))
		for i, child := range v {
			out[i] = s.mcpRedactText(child, secrets)
		}
		return out
	case string:
		return s.mcpRedactText(v, secrets)
	default:
		return v
	}
}

func mcpContainsRedacted(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, mcpRedacted)
	case map[string]any:
		for _, child := range v {
			if mcpContainsRedacted(child) {
				return true
			}
		}
	case map[string]string:
		for _, child := range v {
			if mcpContainsRedacted(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if mcpContainsRedacted(child) {
				return true
			}
		}
	case []string:
		for _, child := range v {
			if mcpContainsRedacted(child) {
				return true
			}
		}
	}
	return false
}

// mcpRedactStructured 先把结构体转成通用 JSON 结构，再脱敏其中的字符串和密钥字段。
// 作业记录、元数据和阶段日志里含有结构体切片，需要先转换，否则深层内容无法被替换。
func (s *Server) mcpRedactStructured(value any) any {
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var generic any
	if json.Unmarshal(data, &generic) != nil {
		return value
	}
	return s.mcpRedact(generic, s.mcpSecretValues())
}
