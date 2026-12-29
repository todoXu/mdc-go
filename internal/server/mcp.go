package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	mcpgo "github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpConfig 是 MCP 服务的配置，保存在 config.json 的 mcp 段。
// MCP 复用主 HTTP 服务的地址和端口，只通过 /mcp 路径访问。
type mcpConfig struct {
	Enabled    bool   `json:"enabled"`
	Token      string `json:"token"`
	AllowWrite bool   `json:"allow_write"`
}

type mcpRuntime struct {
	once    sync.Once
	rpc     *mcpgo.Server
	auditMu sync.Mutex
}

const (
	mcpEndpointPath   = "/mcp"
	mcpMinTokenLength = 16
	mcpMaxTokenLength = 512
)

func (s *Server) mcpSettings() mcpConfig {
	s.mu.RLock()
	raw := append([]byte(nil), s.configs["mcp"]...)
	s.mu.RUnlock()
	var c mcpConfig
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &c)
	}
	return c
}

func (s *Server) mcpWritesAllowed() bool {
	return s.mcpSettings().AllowWrite
}

func (s *Server) requireMCPWrite() error {
	if !s.mcpWritesAllowed() {
		return errors.New("MCP 写操作未启用：请在 Web 设置 → MCP 中开启“允许 AI 修改和删除”")
	}
	return nil
}

// validMCPToken 要求 Token 是 16～512 个可见 ASCII 字符。它会被放进 HTTP 请求头，
// 因此不能包含空格或控制字符。
func validMCPToken(token string) bool {
	if len(token) < mcpMinTokenLength || len(token) > mcpMaxTokenLength {
		return false
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= ' ' || token[i] > '~' {
			return false
		}
	}
	return true
}

func validateMCPConfig(raw json.RawMessage) error {
	var c mcpConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return errors.New("MCP 配置格式无效")
	}
	if c.Enabled && c.Token == "" {
		return errors.New("启用 MCP 前请先设置 Token")
	}
	if c.Token != "" && !validMCPToken(c.Token) {
		return errors.New("MCP Token 长度须为 16～512 个可见 ASCII 字符，不能包含空格")
	}
	return nil
}

func mcpBearerAuthorized(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	value := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return false
	}
	token := strings.TrimSpace(value[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

func (s *Server) mcpRPCServer() *mcpgo.Server {
	r := &s.mcp
	r.once.Do(func() {
		r.rpc = s.newMCPServer()
	})
	return r.rpc
}

func (s *Server) mcpHandler() http.Handler {
	stream := mcpgo.NewStreamableHTTPHandler(
		func(*http.Request) *mcpgo.Server { return s.mcpRPCServer() },
		&mcpgo.StreamableHTTPOptions{
			JSONResponse:        true,
			SessionTimeout:      30 * time.Minute,
			MaxRequestBodyBytes: -1, // 插件安装等工具需要上传较大的 Base64 内容，不限制请求体大小
		},
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mcpEndpointPath {
			http.NotFound(w, r)
			return
		}
		cfg := s.mcpSettings()
		if !cfg.Enabled {
			http.NotFound(w, r)
			return
		}
		if !mcpBearerAuthorized(r, cfg.Token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mdc-go-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(w, r)
	})
}

func (s *Server) getMCPStatus(w http.ResponseWriter, _ *http.Request) {
	cfg := s.mcpSettings()
	writeJSON(w, 200, object{
		"enabled":     cfg.Enabled,
		"allow_write": cfg.AllowWrite,
		"token_set":   cfg.Token != "",
		"endpoint":    mcpEndpointPath,
	})
}
