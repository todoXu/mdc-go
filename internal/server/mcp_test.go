package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/modelcontextprotocol/go-sdk/mcp"

	"mdcng-go/internal/provider"
)

const testMCPToken = "mcp_token_1234567890abcdef"

type mcpTestAuthTransport struct {
	token string
	base  http.RoundTripper
}

func (t mcpTestAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	if t.token != "" {
		clone.Header.Set("Authorization", "Bearer "+t.token)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func mcpConfigure(t *testing.T, s *Server, allowWrite bool) {
	t.Helper()
	body := fmt.Sprintf(`{"enabled":true,"token":%q,"allow_write":%t}`, testMCPToken, allowWrite)
	if response := call(s, "PUT", "/api/config/mcp", body); response.Code != 200 {
		t.Fatalf("enable MCP: %d %s", response.Code, response.Body.String())
	}
}

func mcpTestConnectURL(t *testing.T, baseURL, token string) *mcpgo.ClientSession {
	t.Helper()
	client := mcpgo.NewClient(&mcpgo.Implementation{Name: "mdc-go-test", Version: "test"}, nil)
	transport := &mcpgo.StreamableClientTransport{
		Endpoint:   baseURL + "/mcp",
		HTTPClient: &http.Client{Transport: mcpTestAuthTransport{token: token}, Timeout: 30 * time.Second},
	}
	session, err := client.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func mcpTestConnect(t *testing.T, s *Server, token string) *mcpgo.ClientSession {
	t.Helper()
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return mcpTestConnectURL(t, server.URL, token)
}

func mcpCall(t *testing.T, session *mcpgo.ClientSession, name string, args map[string]any) (string, *mcpgo.CallToolResult) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcpgo.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	var text strings.Builder
	for _, content := range result.Content {
		if value, ok := content.(*mcpgo.TextContent); ok {
			text.WriteString(value.Text)
		}
	}
	return text.String(), result
}

func mcpCallJSON(t *testing.T, session *mcpgo.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	text, result := mcpCall(t, session, name, args)
	if result.IsError {
		t.Fatalf("tool %s failed: %s", name, text)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("tool %s returned non-JSON: %v: %s", name, err, text)
	}
	return payload, text
}

func mcpRawPost(t *testing.T, url, token, body string) int {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func mcpTestPluginZip(t *testing.T, id, manifest, script string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, body := range map[string]string{
		id + "/plugin.json": manifest,
		id + "/main.js":     script,
	} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestMCPConfigValidation(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"enabled":true}`, 400},
		{`{"token":"short"}`, 400},
		{fmt.Sprintf(`{"token":%q}`, "has space in token 123456"), 400},
		{`{"port":19209}`, 400},
		{`{"enabled":false,"token":""}`, 200},
		{fmt.Sprintf(`{"enabled":true,"token":%q,"allow_write":false}`, testMCPToken), 200},
	} {
		response := call(s, "PUT", "/api/config/mcp", test.body)
		if response.Code != test.status {
			t.Fatalf("%s: got %d %s, want %d", test.body, response.Code, response.Body.String(), test.status)
		}
	}
	status := call(s, "GET", "/api/mcp/status", "")
	if status.Code != 200 || strings.Contains(status.Body.String(), testMCPToken) {
		t.Fatalf("status response invalid or leaks token: %d %s", status.Code, status.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(status.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["enabled"] != true || payload["token_set"] != true || payload["endpoint"] != "/mcp" {
		t.Fatalf("unexpected status payload: %v", payload)
	}
}

func TestMCPHTTPAuthAndToolList(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disabled := fmt.Sprintf(`{"enabled":false,"token":%q}`, testMCPToken)
	if response := call(s, "PUT", "/api/config/mcp", disabled); response.Code != 200 {
		t.Fatalf("set disabled config: %d %s", response.Code, response.Body.String())
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	if code := mcpRawPost(t, server.URL+"/mcp", testMCPToken, initialize); code != http.StatusNotFound {
		t.Fatalf("disabled MCP returned %d, want 404", code)
	}
	mcpConfigure(t, s, false)
	if code := mcpRawPost(t, server.URL+"/mcp", "", initialize); code != http.StatusUnauthorized {
		t.Fatalf("missing token returned %d, want 401", code)
	}
	if code := mcpRawPost(t, server.URL+"/mcp", "wrong_token_1234567890", initialize); code != http.StatusUnauthorized {
		t.Fatalf("wrong token returned %d, want 401", code)
	}

	session := mcpTestConnectURL(t, server.URL, testMCPToken)
	toolList, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(toolList.Tools) != 18 {
		t.Fatalf("got %d tools, want 18", len(toolList.Tools))
	}
	names := map[string]bool{}
	for _, tool := range toolList.Tools {
		names[tool.Name] = true
	}
	for _, name := range []string{
		"mdc_get_overview", "mdc_list_scrape_jobs", "mdc_get_scrape_job", "mdc_query_logs",
		"mdc_get_config", "mdc_list_providers", "mdc_diagnose_scrape_job", "mdc_get_bulk_status",
		"mdc_update_config", "mdc_edit_scrape_metadata", "mdc_retry_scrape_job", "mdc_stop_scrape_job",
		"mdc_request_scan", "mdc_test_provider", "mdc_batch_delete_scrape_jobs",
		"mdc_update_provider_config", "mdc_install_provider", "mdc_delete_provider",
	} {
		if !names[name] {
			t.Fatalf("tool %s is missing from tools/list", name)
		}
	}
}

func TestMCPReadToolsAndRedaction(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	secret := "sk-super-secret-123456"
	if response := call(s, "PUT", "/api/config/system", fmt.Sprintf(`{"openai_key":%q,"github_token":%q}`, secret, "ghp_secret_123456")); response.Code != 200 {
		t.Fatalf("set system config: %d %s", response.Code, response.Body.String())
	}
	source := filepath.Join(dir, "ABC-123.mp4")
	if err := os.WriteFile(source, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Format(time.RFC3339Nano)
	s.jobsMu.Lock()
	s.jobs = append(s.jobs, scrapeJob{
		ID: "job-mcp-1", Sequence: 1, Path: source, Directory: dir, Number: "ABC-123", Status: -1,
		Error: "boom api_key=" + secret, SourceErrors: map[string]string{"javdb": "token=" + secret},
		CreatedAt: now, CompletedAt: now, DurationMS: 15,
		Metadata: &provider.Metadata{Number: "ABC-123", Title: "Leaked " + secret, Actors: []string{"Actor One"}},
		Warnings: []string{"warning"},
		Logs: []scrapeEvent{{
			Time: now, Stage: "刮削数据", Message: "failed with Bearer " + testMCPToken,
		}},
	})
	s.jobsMu.Unlock()
	capturedLogs.add(time.Now(), slog.LevelWarn, "mcp-leak-test api_key="+secret+" Bearer "+testMCPToken)
	mcpConfigure(t, s, false)
	session := mcpTestConnect(t, s, testMCPToken)

	overview, _ := mcpCallJSON(t, session, "mdc_get_overview", nil)
	if overview["version"] == nil || overview["mcp"] == nil {
		t.Fatalf("overview missing fields: %v", overview)
	}
	listPayload, _ := mcpCallJSON(t, session, "mdc_list_scrape_jobs", map[string]any{"status": "failed", "keyword": "ABC-123"})
	if total, _ := listPayload["total"].(float64); total != 1 {
		t.Fatalf("list jobs total = %v, want 1 (%v)", listPayload["total"], listPayload)
	}
	items, _ := listPayload["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list jobs returned %d items", len(items))
	}

	detailText, _ := mcpCall(t, session, "mdc_get_scrape_job", map[string]any{"job_id": "job-mcp-1"})
	if strings.Contains(detailText, secret) || strings.Contains(detailText, testMCPToken) {
		t.Fatalf("job detail leaked a secret: %s", detailText)
	}
	if !strings.Contains(detailText, "<redacted>") {
		t.Fatalf("job detail contains no redaction marker: %s", detailText)
	}
	var detailPayload map[string]any
	if err := json.Unmarshal([]byte(detailText), &detailPayload); err != nil {
		t.Fatal(err)
	}
	if detailPayload["logs"] == nil {
		t.Fatal("job detail missing logs")
	}

	logText, _ := mcpCall(t, session, "mdc_query_logs", map[string]any{"keyword": "mcp-leak-test"})
	if strings.Contains(logText, secret) || strings.Contains(logText, testMCPToken) {
		t.Fatalf("log query leaked a secret: %s", logText)
	}
	if !strings.Contains(logText, "<redacted>") {
		t.Fatalf("log query contains no redaction marker: %s", logText)
	}

	configText, _ := mcpCall(t, session, "mdc_get_config", map[string]any{"section": "system"})
	if strings.Contains(configText, secret) {
		t.Fatalf("config leaked a secret: %s", configText)
	}
	var configPayload map[string]any
	if err := json.Unmarshal([]byte(configText), &configPayload); err != nil {
		t.Fatal(err)
	}
	config := configPayload["config"].(map[string]any)
	if config["openai_key"] != "<redacted>" {
		t.Fatalf("openai_key = %v, want <redacted>", config["openai_key"])
	}
	if _, result := mcpCall(t, session, "mdc_get_config", map[string]any{"section": "user"}); !result.IsError {
		t.Fatal("user config should not be readable through MCP")
	}

	diagnoseText, _ := mcpCall(t, session, "mdc_diagnose_scrape_job", map[string]any{"job_id": "job-mcp-1"})
	if strings.Contains(diagnoseText, secret) || strings.Contains(diagnoseText, testMCPToken) {
		t.Fatalf("diagnose leaked a secret: %s", diagnoseText)
	}
	var diagnosePayload map[string]any
	if err := json.Unmarshal([]byte(diagnoseText), &diagnosePayload); err != nil {
		t.Fatal(err)
	}
	files := diagnosePayload["files"].(map[string]any)
	sourceCheck := files["source"].(map[string]any)
	if sourceCheck["exists"] != true {
		t.Fatalf("source file check = %v", sourceCheck)
	}

	providers, _ := mcpCallJSON(t, session, "mdc_list_providers", nil)
	if items, _ := providers["providers"].([]any); len(items) == 0 {
		t.Fatal("provider list is empty")
	}

	errorText, errorResult := mcpCall(t, session, "mdc_update_config", map[string]any{
		"section": "system", "patch": map[string]any{"log_level": "info"},
	})
	if !errorResult.IsError || !strings.Contains(errorText, "未启用") {
		t.Fatalf("write tool should be denied while allow_write is false: %s", errorText)
	}
}

func TestMCPWriteGateAndMetadataEdit(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	mcpConfigure(t, s, false)
	session := mcpTestConnect(t, s, testMCPToken)
	if text, result := mcpCall(t, session, "mdc_update_config", map[string]any{
		"section": "system", "patch": map[string]any{"log_level": "info"},
	}); !result.IsError || !strings.Contains(text, "未启用") {
		t.Fatalf("write should be denied: %s", text)
	}
	if response := call(s, "PUT", "/api/config/mcp", fmt.Sprintf(`{"allow_write":true,"token":%q}`, testMCPToken)); response.Code != 200 {
		t.Fatalf("enable writes: %d %s", response.Code, response.Body.String())
	}
	mcpCallJSON(t, session, "mdc_update_config", map[string]any{
		"section": "system", "patch": map[string]any{"log_level": "info"},
	})
	var system map[string]any
	if err := json.Unmarshal(call(s, "GET", "/api/config/system", "").Body.Bytes(), &system); err != nil {
		t.Fatal(err)
	}
	if system["log_level"] != "info" {
		t.Fatalf("log_level = %v, want info", system["log_level"])
	}
	placeholderText, placeholderResult := mcpCall(t, session, "mdc_update_config", map[string]any{
		"section": "system", "patch": map[string]any{"openai_key": "<redacted>"},
	})
	if !placeholderResult.IsError || !strings.Contains(placeholderText, "占位符") {
		t.Fatalf("redacted placeholder should be rejected: %s", placeholderText)
	}

	now := time.Now().Format(time.RFC3339Nano)
	s.jobsMu.Lock()
	s.jobs = append(s.jobs, scrapeJob{
		ID: "edit-mcp-1", Sequence: 1, Path: filepath.Join(dir, "ABC-123.mp4"), Directory: dir,
		Number: "ABC-123", Status: -1, CreatedAt: now, CompletedAt: now,
		Metadata: &provider.Metadata{Number: "ABC-123", Title: "Old title"},
	})
	s.jobsMu.Unlock()
	payload, _ := mcpCallJSON(t, session, "mdc_edit_scrape_metadata", map[string]any{
		"job_id": "edit-mcp-1", "fields": map[string]any{"title": "New title"},
	})
	if payload["success"] != true {
		t.Fatalf("metadata edit failed: %v", payload)
	}
	s.jobsMu.RLock()
	title := s.jobs[0].Metadata.Title
	s.jobsMu.RUnlock()
	if title != "New title" {
		t.Fatalf("metadata title = %q, want New title", title)
	}
}

func TestMCPProviderPluginAndBatchDelete(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mcpConfigure(t, s, true)
	session := mcpTestConnect(t, s, testMCPToken)

	var providerList map[string]any
	if err := json.Unmarshal(call(s, "GET", "/api/providers", "").Body.Bytes(), &providerList); err != nil {
		t.Fatal(err)
	}
	providerItems, _ := providerList["data"].([]any)
	if len(providerItems) == 0 {
		t.Fatal("no providers installed")
	}
	providerID := ""
	for _, raw := range providerItems {
		item := raw.(map[string]any)
		if item["builtin"] == true {
			providerID, _ = item["id"].(string)
			break
		}
	}
	if providerID == "" {
		t.Fatal("no builtin provider found")
	}

	const cookieSecret = "sessionid=super-secret-cookie"
	payload, _ := mcpCallJSON(t, session, "mdc_update_provider_config", map[string]any{
		"provider_id": providerID,
		"patch":       map[string]any{"cookies": cookieSecret},
	})
	if payload["cookies_configured"] != true {
		t.Fatalf("cookies_configured = %v", payload["cookies_configured"])
	}
	text, _ := mcpCall(t, session, "mdc_list_providers", nil)
	if strings.Contains(text, cookieSecret) || strings.Contains(text, "sessionid=") {
		t.Fatalf("provider list leaked cookies: %s", text)
	}
	var listPayload map[string]any
	if err := json.Unmarshal([]byte(text), &listPayload); err != nil {
		t.Fatal(err)
	}
	providers, _ := listPayload["providers"].([]any)
	found := false
	for _, raw := range providers {
		item := raw.(map[string]any)
		if item["id"] != providerID {
			continue
		}
		found = true
		if item["cookies_configured"] != true {
			t.Fatalf("cookies_configured = %v", item["cookies_configured"])
		}
		config, _ := item["config"].(map[string]any)
		if _, exists := config["cookies"]; exists {
			t.Fatal("provider list returned cookies field")
		}
	}
	if !found {
		t.Fatalf("provider %s missing from list", providerID)
	}

	const optionSecret = "option-secret-token"
	mcpCallJSON(t, session, "mdc_update_provider_config", map[string]any{
		"provider_id": providerID,
		"patch":       map[string]any{"options": map[string]any{"api_token": optionSecret, "keep": "yes"}},
	})
	mcpCallJSON(t, session, "mdc_update_provider_config", map[string]any{
		"provider_id": providerID,
		"patch":       map[string]any{"options": map[string]any{"keep": nil}},
	})
	optionsText, _ := mcpCall(t, session, "mdc_list_providers", nil)
	if strings.Contains(optionsText, optionSecret) {
		t.Fatalf("provider options leaked token: %s", optionsText)
	}

	manifest := `{"api_version":2,"id":"McpTestPlugin","name":"MCP Test Plugin","version":"1.0","engine":"javascript-v1","base_url":"https://example.com"}`
	script := strings.Repeat(" ", (1<<20)+64) + "var plugin={test:function(){},fetch:function(){},image:function(){}};"
	zipData := mcpTestPluginZip(t, "McpTestPlugin", manifest, script)
	encoded := base64.StdEncoding.EncodeToString(zipData)
	installPayload, _ := mcpCallJSON(t, session, "mdc_install_provider", map[string]any{"zip_base64": encoded})
	if installPayload["id"] != "McpTestPlugin" {
		t.Fatalf("install response = %v", installPayload)
	}
	deletePayload, _ := mcpCallJSON(t, session, "mdc_delete_provider", map[string]any{"provider_id": "McpTestPlugin"})
	if deletePayload["success"] != true {
		t.Fatalf("delete plugin response = %v", deletePayload)
	}
	builtinDeleteText, builtinDeleteResult := mcpCall(t, session, "mdc_delete_provider", map[string]any{"provider_id": providerID})
	if !builtinDeleteResult.IsError || !strings.Contains(builtinDeleteText, "内置插件") {
		t.Fatalf("deleting builtin provider should fail: %s", builtinDeleteText)
	}

	now := time.Now().Format(time.RFC3339Nano)
	s.jobsMu.Lock()
	s.jobs = append(s.jobs,
		scrapeJob{ID: "delete-mcp-1", Sequence: 1, Path: filepath.Join(t.TempDir(), "a.mp4"), Status: -1, CreatedAt: now, CompletedAt: now},
		scrapeJob{ID: "delete-mcp-2", Sequence: 2, Path: filepath.Join(t.TempDir(), "b.mp4"), Status: -1, CreatedAt: now, CompletedAt: now},
	)
	s.jobsMu.Unlock()
	batchText, _ := mcpCall(t, session, "mdc_batch_delete_scrape_jobs", map[string]any{
		"ids": []string{"delete-mcp-1", "delete-mcp-2"}, "delete_media": false,
	})
	if !strings.Contains(batchText, `"queued": true`) {
		t.Fatalf("batch delete did not queue: %s", batchText)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		snapshot := s.bulk.snapshot()
		if !snapshot.Running && snapshot.Done >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch delete did not finish: %+v", snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.jobsMu.RLock()
	remaining := 0
	for _, job := range s.jobs {
		if strings.HasPrefix(job.ID, "delete-mcp-") {
			remaining++
		}
	}
	s.jobsMu.RUnlock()
	if remaining != 0 {
		t.Fatalf("%d batch-deleted jobs remain", remaining)
	}
	bulkPayload, _ := mcpCallJSON(t, session, "mdc_get_bulk_status", nil)
	if bulkPayload["running"] != false {
		t.Fatalf("bulk status = %v", bulkPayload)
	}

	auditData, err := os.ReadFile(s.mcpAuditPath())
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	audit := string(auditData)
	if strings.Contains(audit, cookieSecret) || strings.Contains(audit, optionSecret) {
		t.Fatalf("audit log leaked a secret: %s", audit)
	}
	prefix := encoded
	if len(prefix) > 32 {
		prefix = prefix[:32]
	}
	if strings.Contains(audit, prefix) {
		t.Fatal("audit log contains plugin ZIP content")
	}
}

func TestMCPBatchDeleteWithMedia(t *testing.T) {
	s := configureScrapeServer(t)
	root := t.TempDir()
	directory := filepath.Join(root, "IPZZ-034")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(directory, "IPZZ-034.mp4")
	for _, path := range []string{video, filepath.Join(directory, "IPZZ-034.nfo"), filepath.Join(directory, "IPZZ-034-poster.jpg")} {
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	configureDeleteWatchRoot(t, s, root)
	settings, err := s.scrapeSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.jobs = []scrapeJob{{
		ID: "remove-media-mcp", Sequence: 1, Status: 2, Path: video, Output: video,
		Directory: directory, DirectoryID: "library", Number: "IPZZ-034", Settings: &settings,
	}}
	mcpConfigure(t, s, true)
	session := mcpTestConnect(t, s, testMCPToken)
	payload, _ := mcpCallJSON(t, session, "mdc_batch_delete_scrape_jobs", map[string]any{
		"ids": []string{"remove-media-mcp"}, "delete_media": true,
	})
	if payload["queued"] != true || payload["delete_media"] != true {
		t.Fatalf("batch delete response = %v", payload)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		snapshot := s.bulk.snapshot()
		if !snapshot.Running && snapshot.Done >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch delete did not finish: %+v", snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("media folder was not removed: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal("watch root was removed", err)
	}
	s.jobsMu.RLock()
	remaining := len(s.jobs)
	s.jobsMu.RUnlock()
	if remaining != 0 {
		t.Fatalf("%d jobs remain after media delete", remaining)
	}
}
