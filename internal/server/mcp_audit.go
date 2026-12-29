package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	mcpgo "github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpAuditEntry struct {
	Time       string `json:"time"`
	Tool       string `json:"tool"`
	Arguments  any    `json:"arguments,omitempty"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

func (s *Server) mcpAuditPath() string {
	return filepath.Join(filepath.Dir(s.statePath), "mcp-audit.jsonl")
}

func (s *Server) mcpAuditArgs(args any) any {
	if fields, ok := args.(map[string]any); ok {
		copied := make(map[string]any, len(fields))
		for key, value := range fields {
			copied[key] = value
		}
		if value, ok := copied["zip_base64"]; ok {
			text, _ := value.(string)
			copied["zip_base64"] = fmt.Sprintf("<omitted, %d chars>", len(text))
		}
		args = copied
	}
	secrets := s.mcpSecretValues()
	return mcpTruncateAudit(s.mcpRedact(args, secrets), 2048)
}

func mcpTruncateAudit(value any, limit int) any {
	switch v := value.(type) {
	case string:
		runes := []rune(v)
		if len(runes) <= limit {
			return v
		}
		return string(runes[:limit]) + fmt.Sprintf("…(%d chars)", len(runes))
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = mcpTruncateAudit(child, limit)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = mcpTruncateAudit(child, limit)
		}
		return out
	default:
		return v
	}
}

func (s *Server) writeMCPAudit(entry mcpAuditEntry) {
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	path := s.mcpAuditPath()
	s.mcp.auditMu.Lock()
	defer s.mcp.auditMu.Unlock()
	if info, err := os.Stat(path); err == nil && info.Size() >= 5<<20 {
		_ = os.Rename(path, path+".1")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		slog.Warn("[mcp] 创建审计目录失败", "error", err)
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		slog.Warn("[mcp] 写入审计日志失败", "error", err)
		return
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		slog.Warn("[mcp] 写入审计日志失败", "error", err)
	}
}

func (s *Server) mcpAuditMiddleware(next mcpgo.MethodHandler) mcpgo.MethodHandler {
	return func(ctx context.Context, method string, req mcpgo.Request) (mcpgo.Result, error) {
		if method != "tools/call" {
			return next(ctx, method, req)
		}
		params, _ := req.GetParams().(*mcpgo.CallToolParamsRaw)
		toolName := ""
		var args any
		if params != nil {
			toolName = params.Name
			if len(params.Arguments) > 0 {
				_ = json.Unmarshal(params.Arguments, &args)
			}
		}
		start := time.Now()
		result, err := next(ctx, method, req)
		entry := mcpAuditEntry{
			Time:       time.Now().Format(time.RFC3339Nano),
			Tool:       toolName,
			Arguments:  s.mcpAuditArgs(args),
			OK:         err == nil,
			DurationMS: time.Since(start).Milliseconds(),
		}
		secrets := s.mcpSecretValues()
		if err != nil {
			entry.Error = s.mcpRedactText(err.Error(), secrets)
		}
		if call, ok := result.(*mcpgo.CallToolResult); ok && call.IsError {
			entry.OK = false
			if entry.Error == "" {
				entry.Error = "tool returned error"
			}
		}
		s.writeMCPAudit(entry)
		slog.Info("[mcp] 工具调用", "tool", toolName, "ok", entry.OK, "duration_ms", entry.DurationMS)
		return result, err
	}
}
