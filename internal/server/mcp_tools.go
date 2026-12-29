package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	mcpgo "github.com/modelcontextprotocol/go-sdk/mcp"
)

var mcpConfigReadableSections = []string{
	"actress", "common", "custom", "download", "metadata", "mcp", "naming", "nfo", "system", "watermark",
}

var mcpConfigWritableSections = []string{
	"actress", "common", "custom", "download", "metadata", "naming", "nfo", "system", "watermark",
}

var mcpProviderConfigFields = []string{
	"enabled", "base_url", "cookies", "user_agent", "proxy",
	"cooldown_seconds", "request_timeout", "trailer_timeout", "retry_times", "options",
}

func mcpMap(value any) map[string]any {
	m, _ := value.(map[string]any)
	return m
}

func mcpSlice(value any) []any {
	items, _ := value.([]any)
	return items
}

func mcpString(value any) string {
	text, _ := value.(string)
	return text
}

func mcpLen(value any) int {
	if items, ok := value.([]any); ok {
		return len(items)
	}
	return 0
}

func mcpJSONResult(value any) (*mcpgo.CallToolResult, any, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, nil, err
	}
	return &mcpgo.CallToolResult{
		Content: []mcpgo.Content{&mcpgo.TextContent{Text: strings.TrimSuffix(buffer.String(), "\n")}},
	}, nil, nil
}

func mcpBoolPtr(value bool) *bool {
	return &value
}

func mcpTool(name, title, description string, readOnly, destructive, openWorld bool) *mcpgo.Tool {
	tool := &mcpgo.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		Annotations: &mcpgo.ToolAnnotations{
			Title:         title,
			ReadOnlyHint:  readOnly,
			OpenWorldHint: mcpBoolPtr(openWorld),
		},
	}
	if !readOnly {
		tool.Annotations.DestructiveHint = mcpBoolPtr(destructive)
	}
	return tool
}

// addMCPTool 统一处理写权限检查、结果序列化和错误返回。
func addMCPTool[In any](s *Server, server *mcpgo.Server, tool *mcpgo.Tool, handler func(context.Context, In) (any, error)) {
	mcpgo.AddTool(server, tool, func(ctx context.Context, _ *mcpgo.CallToolRequest, input In) (*mcpgo.CallToolResult, any, error) {
		if !tool.Annotations.ReadOnlyHint {
			if err := s.requireMCPWrite(); err != nil {
				return nil, nil, err
			}
		}
		result, err := handler(ctx, input)
		if err != nil {
			return nil, nil, err
		}
		return mcpJSONResult(result)
	})
}

func (s *Server) newMCPServer() *mcpgo.Server {
	server := mcpgo.NewServer(
		&mcpgo.Implementation{Name: "mdc-go", Version: Version},
		&mcpgo.ServerOptions{
			Capabilities: &mcpgo.ServerCapabilities{},
			Instructions: "mdc-go 是本地媒体刮削和整理工具。先用只读工具查看状态、日志、配置和任务；修改配置、编辑刮削数据、删除记录或管理插件前，先向用户说明将要改变什么。",
		},
	)
	server.AddReceivingMiddleware(s.mcpAuditMiddleware)

	addMCPTool(s, server, mcpTool(
		"mdc_get_overview",
		"查看服务概览",
		"查看 mdc-go 的总体运行情况：版本、刮削队列统计、监控状态、数据库状态、批量任务、日志状态和 MCP 写权限。",
		true, false, false,
	), s.mcpToolOverview)
	addMCPTool(s, server, mcpTool(
		"mdc_list_scrape_jobs",
		"查看刮削记录",
		"分页查询刮削记录，可按状态、番号、关键词、监控目录和来源筛选。列表不包含完整元数据和阶段日志。",
		true, false, false,
	), s.mcpToolListScrapeJobs)
	addMCPTool(s, server, mcpTool(
		"mdc_get_scrape_job",
		"查看刮削记录详情",
		"查看单条刮削记录的完整详情，包括元数据、阶段日志、数据源结果与失败原因、文件信息和输出路径。",
		true, false, false,
	), s.mcpToolGetScrapeJob)
	addMCPTool(s, server, mcpTool(
		"mdc_query_logs",
		"查询日志",
		"查询 mdc-go 当前进程内存中的日志（最多最近 5000 条），可按级别、关键词和 RFC3339 时间范围筛选。返回内容已脱敏。",
		true, false, false,
	), s.mcpToolQueryLogs)
	addMCPTool(s, server, mcpTool(
		"mdc_get_config",
		"读取配置",
		"读取指定配置段。user 段和密钥值不会返回，密钥字段显示为 <redacted>。可读段：actress、common、custom、download、metadata、mcp、naming、nfo、system、watermark。",
		true, false, false,
	), s.mcpToolGetConfig)
	addMCPTool(s, server, mcpTool(
		"mdc_list_providers",
		"查看数据源",
		"查看数据源插件列表及其配置摘要。Cookies 等凭证不会返回，只返回 cookies_configured。",
		true, false, false,
	), s.mcpToolListProviders)
	addMCPTool(s, server, mcpTool(
		"mdc_diagnose_scrape_job",
		"诊断单条任务",
		"汇总单条任务的排查信息：元数据与阶段日志、数据源失败原因、源文件和输出文件是否存在、监控目录状态、数据源启用状态和相关系统日志。",
		true, false, false,
	), s.mcpToolDiagnoseScrapeJob)
	addMCPTool(s, server, mcpTool(
		"mdc_get_bulk_status",
		"查看批量任务状态",
		"查看当前批量任务（批量重新刮削或批量删除）的进度和失败明细。",
		true, false, false,
	), s.mcpToolGetBulkStatus)

	addMCPTool(s, server, mcpTool(
		"mdc_update_config",
		"修改配置",
		"修改配置段并立即保存。使用现有配置合并逻辑；不允许修改 user 和 mcp 配置段。patch 中不能包含 <redacted> 占位符。修改某些字段可能停止正在运行的任务，请先用 mdc_get_config 读取当前值。",
		false, true, false,
	), s.mcpToolUpdateConfig)
	addMCPTool(s, server, mcpTool(
		"mdc_edit_scrape_metadata",
		"修改刮削数据",
		"修改单条刮削记录的元数据。可能重写 NFO/图片、触发文件移动或重命名、刷新 Emby；处理中的记录会被拒绝。fields 使用现有可编辑字段。",
		false, true, false,
	), s.mcpToolEditScrapeMetadata)
	addMCPTool(s, server, mcpTool(
		"mdc_retry_scrape_job",
		"重试刮削任务",
		"重新排队刮削一条记录，使用现有重试逻辑。",
		false, true, false,
	), s.mcpToolRetryScrapeJob)
	addMCPTool(s, server, mcpTool(
		"mdc_stop_scrape_job",
		"停止刮削任务",
		"停止等待中或处理中的一条记录。",
		false, false, false,
	), s.mcpToolStopScrapeJob)
	addMCPTool(s, server, mcpTool(
		"mdc_request_scan",
		"触发监控扫描",
		"立即触发一次监控扫描。",
		false, false, false,
	), s.mcpToolRequestScan)
	addMCPTool(s, server, mcpTool(
		"mdc_test_provider",
		"测试数据源",
		"对指定数据源发起一次真实连接测试，可能访问外部网络。",
		false, false, true,
	), s.mcpToolTestProvider)
	addMCPTool(s, server, mcpTool(
		"mdc_batch_delete_scrape_jobs",
		"批量删除刮削记录",
		"后台批量删除刮削记录。ids 为显式记录 ID 列表，delete_media=true 时同时删除源视频、NFO、图片、预告片以及变空的产物目录，delete_media=false 时只删除记录。同一时间只能执行一个批量任务。",
		false, true, false,
	), s.mcpToolBatchDeleteScrapeJobs)
	addMCPTool(s, server, mcpTool(
		"mdc_update_provider_config",
		"修改数据源配置",
		"部分更新数据源配置。patch 只包含要修改的字段；cookies 不传保持原值，传空字符串清空，传新值替换；options 按键合并，值为 null 删除该键。不会返回 Cookies 等凭证。",
		false, true, false,
	), s.mcpToolUpdateProviderConfig)
	addMCPTool(s, server, mcpTool(
		"mdc_install_provider",
		"安装数据源插件",
		"安装数据源插件包。zip_base64 是 ZIP 文件的 Base64 内容；ZIP 只允许 plugin.json 和 main.js，同 ID 已安装时需先删除，内置插件不能覆盖。不限制 ZIP 或文件大小。",
		false, false, false,
	), s.mcpToolInstallProvider)
	addMCPTool(s, server, mcpTool(
		"mdc_delete_provider",
		"删除数据源插件",
		"删除已安装的用户数据源插件及其配置文件（包括 Cookies 等）。内置插件不能删除。",
		false, true, false,
	), s.mcpToolDeleteProvider)

	return server
}

type mcpEmptyInput struct{}

type mcpListScrapeJobsInput struct {
	Status      string `json:"status,omitempty" jsonschema:"按状态筛选：waiting、running、success、failed、stopped"`
	Keyword     string `json:"keyword,omitempty" jsonschema:"在番号、标题、演员、路径、输出、错误和数据源失败原因中搜索"`
	Number      string `json:"number,omitempty" jsonschema:"按番号筛选，不区分大小写"`
	DirectoryID string `json:"directory_id,omitempty" jsonschema:"按监控目录 ID 筛选"`
	Source      string `json:"source,omitempty" jsonschema:"按任务来源筛选，例如 watcher 或 manual"`
	Limit       int    `json:"limit,omitempty" jsonschema:"最多返回的条数，默认 20，范围 1～100"`
	Offset      int    `json:"offset,omitempty" jsonschema:"跳过前面的条数，默认 0"`
}

type mcpJobIDInput struct {
	JobID string `json:"job_id" jsonschema:"刮削记录 ID"`
}

type mcpQueryLogsInput struct {
	Level   string `json:"level,omitempty" jsonschema:"日志级别：debug、info、warning 或 error；warning 也可写成 warn"`
	Keyword string `json:"keyword,omitempty" jsonschema:"在日志消息中搜索的关键词，不区分大小写"`
	Since   string `json:"since,omitempty" jsonschema:"起始时间，RFC3339 格式，例如 2026-01-02T15:04:05+08:00"`
	Until   string `json:"until,omitempty" jsonschema:"结束时间，RFC3339 格式"`
	Limit   int    `json:"limit,omitempty" jsonschema:"返回条数，默认 100，范围 1～500"`
}

type mcpGetConfigInput struct {
	Section string `json:"section" jsonschema:"配置段名称"`
}

type mcpUpdateConfigInput struct {
	Section string         `json:"section" jsonschema:"配置段名称"`
	Patch   map[string]any `json:"patch" jsonschema:"要合并的配置字段，按现有配置合并规则处理"`
}

type mcpEditScrapeMetadataInput struct {
	JobID   string            `json:"job_id" jsonschema:"刮削记录 ID"`
	Fields  map[string]any    `json:"fields" jsonschema:"要修改的元数据字段"`
	Sources map[string]string `json:"sources,omitempty" jsonschema:"可选的字段来源数据源 ID 映射"`
}

type mcpBatchDeleteInput struct {
	IDs         []string `json:"ids" jsonschema:"要删除的刮削记录 ID 列表"`
	DeleteMedia bool     `json:"delete_media" jsonschema:"是否同时删除源视频、NFO、图片、预告片等本地媒体文件"`
}

type mcpTestProviderInput struct {
	ProviderID string `json:"provider_id" jsonschema:"数据源 ID"`
}

type mcpUpdateProviderConfigInput struct {
	ProviderID string         `json:"provider_id" jsonschema:"数据源 ID"`
	Patch      map[string]any `json:"patch" jsonschema:"只包含要修改的数据源配置字段"`
}

type mcpInstallProviderInput struct {
	ZipBase64 string `json:"zip_base64" jsonschema:"插件 ZIP 文件的 Base64 内容"`
}

func mcpJobStatusName(status int) string {
	switch status {
	case 0:
		return "waiting"
	case 1:
		return "running"
	case 2:
		return "success"
	case -1:
		return "failed"
	case -2:
		return "stopped"
	default:
		return "unknown"
	}
}

func mcpJobStatusCode(name string) (int, bool) {
	switch name {
	case "waiting":
		return 0, true
	case "running":
		return 1, true
	case "success", "completed", "done":
		return 2, true
	case "failed", "error":
		return -1, true
	case "stopped", "interrupted":
		return -2, true
	default:
		return 0, false
	}
}

func mcpContainsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func mcpJobMatchesKeyword(job *scrapeJob, keyword string) bool {
	needle := strings.ToLower(keyword)
	fields := []string{job.Path, job.Number, job.Output, job.Error, job.Source, job.Directory, job.StopNote}
	if job.Metadata != nil {
		fields = append(fields, job.Metadata.Title, job.Metadata.OriginalTitle, job.Metadata.Outline)
		fields = append(fields, job.Metadata.Actors...)
		fields = append(fields, job.Metadata.Tags...)
	}
	for _, reason := range job.SourceErrors {
		fields = append(fields, reason)
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

// mcpJobSummary 生成列表用的记录摘要，调用方需要持有 jobsMu 读锁。
func mcpJobSummary(job *scrapeJob) object {
	summary := object{
		"id":           job.ID,
		"sequence":     job.Sequence,
		"status":       mcpJobStatusName(job.Status),
		"status_code":  job.Status,
		"number":       job.Number,
		"path":         job.Path,
		"directory":    job.Directory,
		"directory_id": job.DirectoryID,
		"source":       job.Source,
		"link_mode":    job.LinkMode,
		"has_subtitle": job.HasSubtitle,
		"created_at":   job.CreatedAt,
		"started_at":   job.StartedAt,
		"completed_at": job.CompletedAt,
		"duration_ms":  job.DurationMS,
		"logs_count":   len(job.Logs),
		"file_info":    job.FileInfo,
	}
	if job.Output != "" {
		summary["output"] = job.Output
	}
	if job.Error != "" {
		summary["error"] = job.Error
	}
	if job.StopNote != "" {
		summary["stop_note"] = job.StopNote
	}
	if len(job.Warnings) > 0 {
		summary["warnings"] = append([]string(nil), job.Warnings...)
	}
	if len(job.SourceErrors) > 0 {
		summary["source_errors"] = job.SourceErrors
	}
	if job.Metadata != nil {
		summary["has_metadata"] = true
		if job.Metadata.Title != "" {
			summary["title"] = job.Metadata.Title
		}
	} else {
		summary["has_metadata"] = false
	}
	if len(job.Actors) > 0 {
		summary["actors"] = append([]string(nil), job.Actors...)
	} else if job.Metadata != nil && len(job.Metadata.Actors) > 0 {
		summary["actors"] = append([]string(nil), job.Metadata.Actors...)
	}
	if job.Status == 1 {
		summary["progress"] = jobProgress(job)
		summary["phase"] = jobPhase(job)
	}
	return summary
}

func mcpJobDetail(job scrapeJob) object {
	detail := mcpJobSummary(&job)
	detail["metadata"] = job.Metadata
	detail["source_results"] = job.SourceResults
	detail["provenance"] = job.Provenance
	detail["logs"] = job.Logs
	return detail
}

// mcpLoadJob 复制出一条记录，避免后续处理时与任务执行并发读写。
func (s *Server) mcpLoadJob(id string) (scrapeJob, bool) {
	s.jobsMu.RLock()
	defer s.jobsMu.RUnlock()
	for i := range s.jobs {
		if s.jobs[i].ID != id {
			continue
		}
		job := s.jobs[i]
		job.Logs = append([]scrapeEvent(nil), job.Logs...)
		job.Warnings = append([]string(nil), job.Warnings...)
		job.Actors = append([]string(nil), job.Actors...)
		job.SourceErrors = maps.Clone(job.SourceErrors)
		job.Provenance = maps.Clone(job.Provenance)
		job.SourceResults = maps.Clone(job.SourceResults)
		if job.Metadata != nil {
			meta := *job.Metadata
			meta.ImagePreviews = nil
			meta.LocalImages = nil
			job.Metadata = &meta
		}
		return job, true
	}
	return scrapeJob{}, false
}

func (s *Server) mcpToolOverview(ctx context.Context, _ mcpEmptyInput) (any, error) {
	var monitor, watch, database, batch, logs map[string]any
	if err := s.mcpGetJSON(ctx, "/api/system/monitor", &monitor); err != nil {
		return nil, err
	}
	if err := s.mcpGetJSON(ctx, "/api/watcher/status", &watch); err != nil {
		return nil, err
	}
	if err := s.mcpGetJSON(ctx, "/api/system/database", &database); err != nil {
		return nil, err
	}
	if err := s.mcpGetJSON(ctx, "/api/scrape/batch", &batch); err != nil {
		return nil, err
	}
	if err := s.mcpGetJSON(ctx, "/api/system/logs?limit=1", &logs); err != nil {
		return nil, err
	}
	scrape := mcpMap(monitor["scrape"])
	cfg := s.mcpSettings()
	return object{
		"version":  Version,
		"platform": runtime.GOOS,
		"scrape": object{
			"workers": scrape["total_workers"],
			"waiting": scrape["waiting"],
			"running": mcpLen(scrape["current_tasks"]),
			"success": scrape["success"],
			"error":   scrape["error"],
		},
		"watcher": object{
			"enabled":     watch["enabled"],
			"running":     watch["running"],
			"last_scan":   watch["last_scan"],
			"next_scan":   watch["next_scan"],
			"directories": watch["directories"],
		},
		"database": database,
		"bulk":     batch,
		"logs": object{
			"level":       logs["level"],
			"capacity":    logs["capacity"],
			"total_count": logs["total_count"],
			"file":        logs["file"],
		},
		"mcp": object{
			"enabled":     cfg.Enabled,
			"allow_write": cfg.AllowWrite,
			"endpoint":    mcpEndpointPath,
		},
	}, nil
}

func (s *Server) mcpToolListScrapeJobs(_ context.Context, in mcpListScrapeJobsInput) (any, error) {
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("limit 须在 1～100 之间")
	}
	if in.Offset < 0 {
		return nil, errors.New("offset 不能小于 0")
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	statusCode := 0
	filterStatus := status != ""
	if filterStatus {
		var ok bool
		statusCode, ok = mcpJobStatusCode(status)
		if !ok {
			return nil, errors.New("status 须为 waiting、running、success、failed、stopped 之一")
		}
	}
	number := strings.TrimSpace(in.Number)
	directoryID := strings.TrimSpace(in.DirectoryID)
	source := strings.TrimSpace(in.Source)
	keyword := strings.TrimSpace(in.Keyword)

	s.jobsMu.RLock()
	items := make([]object, 0, limit)
	total := 0
	for i := len(s.jobs) - 1; i >= 0; i-- {
		job := &s.jobs[i]
		if filterStatus && job.Status != statusCode {
			continue
		}
		if number != "" && !strings.EqualFold(job.Number, number) {
			continue
		}
		if directoryID != "" && job.DirectoryID != directoryID {
			continue
		}
		if source != "" && !strings.EqualFold(job.Source, source) {
			continue
		}
		if keyword != "" && !mcpJobMatchesKeyword(job, keyword) {
			continue
		}
		total++
		if total <= in.Offset || len(items) >= limit {
			continue
		}
		items = append(items, mcpJobSummary(job))
	}
	s.jobsMu.RUnlock()
	result := object{
		"total":    total,
		"offset":   in.Offset,
		"limit":    limit,
		"has_more": in.Offset+len(items) < total,
		"items":    items,
	}
	return s.mcpRedactStructured(result), nil
}

func (s *Server) mcpToolGetScrapeJob(_ context.Context, in mcpJobIDInput) (any, error) {
	id := strings.TrimSpace(in.JobID)
	if id == "" {
		return nil, errors.New("job_id 不能为空")
	}
	job, ok := s.mcpLoadJob(id)
	if !ok {
		return nil, fmt.Errorf("找不到刮削记录 %q", id)
	}
	return s.mcpRedactStructured(mcpJobDetail(job)), nil
}

func (s *Server) mcpToolQueryLogs(_ context.Context, in mcpQueryLogsInput) (any, error) {
	limit := in.Limit
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 500 {
		return nil, errors.New("limit 须在 1～500 之间")
	}
	level := strings.ToLower(strings.TrimSpace(in.Level))
	if level == "warn" {
		level = "warning"
	}
	if level != "" && level != "debug" && level != "info" && level != "warning" && level != "error" {
		return nil, errors.New("level 须为 debug、info、warning 或 error")
	}
	parseTime := func(value, name string) (time.Time, bool, error) {
		value = strings.TrimSpace(value)
		if value == "" {
			return time.Time{}, false, nil
		}
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("%s 须为 RFC3339 时间，例如 2026-01-02T15:04:05+08:00", name)
		}
		return parsed, true, nil
	}
	since, hasSince, err := parseTime(in.Since, "since")
	if err != nil {
		return nil, err
	}
	until, hasUntil, err := parseTime(in.Until, "until")
	if err != nil {
		return nil, err
	}
	keyword := strings.ToLower(strings.TrimSpace(in.Keyword))
	entries := capturedLogs.ordered()
	matched := make([]logEntry, 0, len(entries))
	for _, entry := range entries {
		if level != "" && entry.Level != level {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(entry.Message), keyword) {
			continue
		}
		if hasSince || hasUntil {
			when, err := time.Parse(time.RFC3339Nano, entry.Time)
			if err != nil {
				continue
			}
			if hasSince && when.Before(since) {
				continue
			}
			if hasUntil && when.After(until) {
				continue
			}
		}
		matched = append(matched, entry)
	}
	total := len(matched)
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	secrets := s.mcpSecretValues()
	items := make([]object, 0, len(matched))
	for _, entry := range matched {
		items = append(items, object{
			"seq":     entry.Seq,
			"time":    entry.Time,
			"level":   entry.Level,
			"message": s.mcpRedactText(entry.Message, secrets),
		})
	}
	enabled, path := capturedLogs.fileStatus()
	return object{
		"total_matched": total,
		"returned":      len(items),
		"limit":         limit,
		"truncated":     total > len(items),
		"capacity":      logCapacity,
		"current_level": levelName(logLevel.Level()),
		"file": object{
			"enabled": enabled,
			"path":    path,
		},
		"items": items,
	}, nil
}

func (s *Server) mcpToolGetConfig(_ context.Context, in mcpGetConfigInput) (any, error) {
	section := strings.TrimSpace(in.Section)
	if !mcpContainsString(mcpConfigReadableSections, section) {
		return nil, fmt.Errorf("不支持读取配置段 %q；可读配置段：%s", section, strings.Join(mcpConfigReadableSections, "、"))
	}
	s.mu.RLock()
	raw := append(json.RawMessage(nil), s.configs[section]...)
	s.mu.RUnlock()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("读取配置段 %s 失败", section)
	}
	return object{
		"section": section,
		"config":  s.mcpRedact(value, s.mcpSecretValues()),
		"note":    "密钥或凭证字段以 <redacted> 代替；空字符串表示未设置。",
	}, nil
}

func (s *Server) mcpToolListProviders(ctx context.Context, _ mcpEmptyInput) (any, error) {
	var payload map[string]any
	if err := s.mcpGetJSON(ctx, "/api/providers", &payload); err != nil {
		return nil, err
	}
	secrets := s.mcpSecretValues()
	entries := make([]object, 0, len(mcpSlice(payload["data"])))
	for _, raw := range mcpSlice(payload["data"]) {
		item := mcpMap(raw)
		id := mcpString(item["id"])
		entry := object{
			"id":       id,
			"name":     item["name"],
			"version":  item["version"],
			"engine":   item["engine"],
			"base_url": item["base_url"],
			"enabled":  item["enabled"],
			"login":    item["login"],
			"builtin":  item["builtin"],
		}
		if id != "" {
			var config map[string]any
			if err := s.mcpGetJSON(ctx, "/api/providers/"+url.PathEscape(id)+"/config", &config); err != nil {
				entry["config_error"] = err.Error()
			} else {
				entry["cookies_configured"] = mcpString(config["cookies"]) != ""
				redacted := mcpMap(s.mcpRedact(config, secrets))
				delete(redacted, "cookies")
				entry["config"] = redacted
			}
		}
		entries = append(entries, entry)
	}
	return object{"providers": entries}, nil
}

func (s *Server) mcpProviderStatuses(ctx context.Context) ([]object, error) {
	var payload map[string]any
	if err := s.mcpGetJSON(ctx, "/api/providers", &payload); err != nil {
		return nil, err
	}
	items := mcpSlice(payload["data"])
	result := make([]object, 0, len(items))
	for _, raw := range items {
		item := mcpMap(raw)
		result = append(result, object{
			"id":      item["id"],
			"name":    item["name"],
			"enabled": item["enabled"],
			"builtin": item["builtin"],
		})
	}
	return result, nil
}

func mcpFileCheck(path string) object {
	info, err := os.Stat(path)
	if err != nil {
		return object{"path": path, "exists": false, "error": err.Error()}
	}
	return object{
		"path":       path,
		"exists":     true,
		"is_dir":     info.IsDir(),
		"is_regular": info.Mode().IsRegular(),
		"size_bytes": info.Size(),
		"modified":   info.ModTime().Format(time.RFC3339Nano),
	}
}

func (s *Server) mcpRelatedJobLogs(job scrapeJob, limit int) []object {
	entries := capturedLogs.ordered()
	secrets := s.mcpSecretValues()
	matches := make([]logEntry, 0)
	for _, entry := range entries {
		if (job.ID != "" && strings.Contains(entry.Message, job.ID)) ||
			(job.Path != "" && strings.Contains(entry.Message, job.Path)) {
			matches = append(matches, entry)
		}
	}
	if len(matches) > limit {
		matches = matches[len(matches)-limit:]
	}
	items := make([]object, 0, len(matches))
	for _, entry := range matches {
		items = append(items, object{
			"seq":     entry.Seq,
			"time":    entry.Time,
			"level":   entry.Level,
			"message": s.mcpRedactText(entry.Message, secrets),
		})
	}
	return items
}

func (s *Server) mcpToolDiagnoseScrapeJob(ctx context.Context, in mcpJobIDInput) (any, error) {
	id := strings.TrimSpace(in.JobID)
	if id == "" {
		return nil, errors.New("job_id 不能为空")
	}
	job, ok := s.mcpLoadJob(id)
	if !ok {
		return nil, fmt.Errorf("找不到刮削记录 %q", id)
	}
	fileChecks := object{}
	if job.Path != "" {
		fileChecks["source"] = mcpFileCheck(job.Path)
	}
	if job.Output != "" {
		fileChecks["output"] = mcpFileCheck(job.Output)
	}
	var watchDirectory any
	for _, directory := range s.currentWatchConfig().Directories {
		if directory.ID == job.DirectoryID {
			watchDirectory = object{"id": directory.ID, "path": directory.Path, "enabled": directory.Enabled}
			break
		}
	}
	watch := object{}
	var watcher map[string]any
	if err := s.mcpGetJSON(ctx, "/api/watcher/status", &watcher); err != nil {
		watch["error"] = err.Error()
	} else {
		watch["enabled"] = watcher["enabled"]
		watch["running"] = watcher["running"]
		watch["last_scan"] = watcher["last_scan"]
		watch["next_scan"] = watcher["next_scan"]
		for _, raw := range mcpSlice(watcher["directories"]) {
			item := mcpMap(raw)
			if mcpString(item["id"]) == job.DirectoryID {
				watch["directory"] = item
				break
			}
		}
	}
	providers, providerErr := s.mcpProviderStatuses(ctx)
	result := object{
		"job":             mcpJobDetail(job),
		"files":           fileChecks,
		"watch_directory": watchDirectory,
		"watch":           watch,
		"providers":       providers,
		"related_logs":    s.mcpRelatedJobLogs(job, 80),
		"notes": []string{
			"job.source_errors 是最近一次抓取中失败的数据源及原因。",
			"job.logs 是该任务自己的阶段日志，related_logs 是按任务 ID 或路径匹配到的系统日志。",
			"files 是当前磁盘检查结果。",
		},
	}
	if providerErr != nil {
		result["providers_error"] = providerErr.Error()
	}
	return s.mcpRedactStructured(result), nil
}

func (s *Server) mcpToolGetBulkStatus(ctx context.Context, _ mcpEmptyInput) (any, error) {
	var payload map[string]any
	if err := s.mcpGetJSON(ctx, "/api/scrape/batch", &payload); err != nil {
		return nil, err
	}
	return s.mcpRedactStructured(payload), nil
}

func (s *Server) mcpInternal(ctx context.Context, method, path string, body []byte, contentType string) (int, object, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req = req.WithContext(withInternalAdminAuth(ctx))
	if contentType != "" && body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, req)
	payload := object{}
	if recorder.Body.Len() > 0 {
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	}
	return recorder.Code, payload, nil
}

func (s *Server) mcpInternalJSON(ctx context.Context, method, path string, body any) (int, object, error) {
	var data []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		data = encoded
	}
	return s.mcpInternal(ctx, method, path, data, "application/json")
}

func (s *Server) mcpGetJSON(ctx context.Context, path string, out *map[string]any) error {
	code, payload, err := s.mcpInternalJSON(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		return mcpAPIError(code, payload)
	}
	*out = payload
	return nil
}

func (s *Server) mcpInternalWrite(ctx context.Context, method, path string, body any) (object, error) {
	code, payload, err := s.mcpInternalJSON(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if code < 200 || code >= 300 {
		return nil, mcpAPIError(code, payload)
	}
	return payload, nil
}

func mcpAPIError(status int, payload object) error {
	if payload != nil {
		if message, ok := payload["message"].(string); ok && message != "" {
			if code, ok := payload["error"].(string); ok && code != "" {
				return fmt.Errorf("%s（%s）", message, code)
			}
			return errors.New(message)
		}
		if code, ok := payload["error"].(string); ok && code != "" {
			return fmt.Errorf("接口返回错误：%s（HTTP %d）", code, status)
		}
	}
	return fmt.Errorf("接口返回 HTTP %d", status)
}

func (s *Server) mcpToolUpdateConfig(ctx context.Context, in mcpUpdateConfigInput) (any, error) {
	section := strings.TrimSpace(in.Section)
	if !mcpContainsString(mcpConfigWritableSections, section) {
		return nil, fmt.Errorf("不支持通过 MCP 修改配置段 %q；可修改配置段：%s", section, strings.Join(mcpConfigWritableSections, "、"))
	}
	if len(in.Patch) == 0 {
		return nil, errors.New("patch 不能为空")
	}
	if mcpContainsRedacted(in.Patch) {
		return nil, errors.New("patch 中包含 <redacted> 占位符；请传入真实值，或删除不想修改的字段")
	}
	result, err := s.mcpInternalWrite(ctx, "PUT", "/api/config/"+url.PathEscape(section), in.Patch)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "section": section, "result": result}, nil
}

func (s *Server) mcpToolEditScrapeMetadata(ctx context.Context, in mcpEditScrapeMetadataInput) (any, error) {
	id := strings.TrimSpace(in.JobID)
	if id == "" {
		return nil, errors.New("job_id 不能为空")
	}
	if len(in.Fields) == 0 {
		return nil, errors.New("fields 不能为空")
	}
	body := object{"fields": in.Fields}
	if len(in.Sources) > 0 {
		body["sources"] = in.Sources
	}
	operationCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	result, err := s.mcpInternalWrite(operationCtx, "PUT", "/api/scrape/jobs/"+url.PathEscape(id)+"/metadata", body)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "job_id": id, "result": result}, nil
}

func (s *Server) mcpJobAction(ctx context.Context, in mcpJobIDInput, action string) (any, error) {
	id := strings.TrimSpace(in.JobID)
	if id == "" {
		return nil, errors.New("job_id 不能为空")
	}
	result, err := s.mcpInternalWrite(ctx, "POST", "/api/scrape/jobs/"+url.PathEscape(id)+"/"+action, nil)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "job_id": id, "action": action, "result": result}, nil
}

func (s *Server) mcpToolRetryScrapeJob(ctx context.Context, in mcpJobIDInput) (any, error) {
	return s.mcpJobAction(ctx, in, "retry")
}

func (s *Server) mcpToolStopScrapeJob(ctx context.Context, in mcpJobIDInput) (any, error) {
	return s.mcpJobAction(ctx, in, "stop")
}

func (s *Server) mcpToolRequestScan(ctx context.Context, _ mcpEmptyInput) (any, error) {
	result, err := s.mcpInternalWrite(ctx, "POST", "/api/watcher/scan", nil)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "result": result}, nil
}

func (s *Server) mcpToolTestProvider(ctx context.Context, in mcpTestProviderInput) (any, error) {
	id := strings.TrimSpace(in.ProviderID)
	if id == "" {
		return nil, errors.New("provider_id 不能为空")
	}
	result, err := s.mcpInternalWrite(ctx, "POST", "/api/providers/"+url.PathEscape(id)+"/test", nil)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "provider_id": id, "result": result}, nil
}

func (s *Server) mcpToolBatchDeleteScrapeJobs(ctx context.Context, in mcpBatchDeleteInput) (any, error) {
	if len(in.IDs) == 0 {
		return nil, errors.New("ids 不能为空")
	}
	result, err := s.mcpInternalWrite(ctx, "POST", "/api/scrape/batch/delete", object{
		"ids":          in.IDs,
		"delete_media": in.DeleteMedia,
	})
	if err != nil {
		return nil, err
	}
	return object{"queued": true, "delete_media": in.DeleteMedia, "result": result}, nil
}

func (s *Server) mcpToolUpdateProviderConfig(ctx context.Context, in mcpUpdateProviderConfigInput) (any, error) {
	id := strings.TrimSpace(in.ProviderID)
	if id == "" {
		return nil, errors.New("provider_id 不能为空")
	}
	if len(in.Patch) == 0 {
		return nil, errors.New("patch 不能为空")
	}
	for key := range in.Patch {
		if !mcpContainsString(mcpProviderConfigFields, key) {
			return nil, fmt.Errorf("不支持的数据源配置字段 %q；可用字段：%s", key, strings.Join(mcpProviderConfigFields, "、"))
		}
	}
	if mcpContainsRedacted(in.Patch) {
		return nil, errors.New("patch 中包含 <redacted> 占位符；请传入真实值，或删除不想修改的字段")
	}
	var current map[string]any
	if err := s.mcpGetJSON(ctx, "/api/providers/"+url.PathEscape(id)+"/config", &current); err != nil {
		return nil, err
	}
	next := make(map[string]any, len(current))
	for key, value := range current {
		next[key] = value
	}
	changed := make([]string, 0, len(in.Patch))
	for _, key := range []string{"enabled", "base_url", "cookies", "user_agent", "proxy", "cooldown_seconds", "request_timeout", "trailer_timeout", "retry_times"} {
		value, ok := in.Patch[key]
		if !ok {
			continue
		}
		next[key] = value
		changed = append(changed, key)
	}
	if rawOptions, ok := in.Patch["options"]; ok {
		patchOptions, ok := rawOptions.(map[string]any)
		if !ok {
			return nil, errors.New("options 必须是对象")
		}
		options := make(map[string]any)
		for key, value := range mcpMap(current["options"]) {
			options[key] = value
		}
		for key, value := range patchOptions {
			if value == nil {
				delete(options, key)
			} else {
				options[key] = value
			}
		}
		next["options"] = options
		changed = append(changed, "options")
	}
	result, err := s.mcpInternalWrite(ctx, "PUT", "/api/providers/"+url.PathEscape(id)+"/config", next)
	if err != nil {
		return nil, err
	}
	cookiesConfigured := false
	if cookies, ok := next["cookies"].(string); ok && cookies != "" {
		cookiesConfigured = true
	}
	return object{
		"success":            true,
		"provider_id":        id,
		"changed_fields":     changed,
		"cookies_configured": cookiesConfigured,
		"result":             result,
	}, nil
}

func (s *Server) mcpToolInstallProvider(ctx context.Context, in mcpInstallProviderInput) (any, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.ZipBase64))
	if err != nil {
		return nil, errors.New("zip_base64 必须是合法的 Base64 内容")
	}
	if len(data) == 0 {
		return nil, errors.New("插件 ZIP 不能为空")
	}
	code, payload, err := s.mcpInternal(ctx, "POST", "/api/providers/install", data, "application/zip")
	if err != nil {
		return nil, err
	}
	if code < 200 || code >= 300 {
		return nil, mcpAPIError(code, payload)
	}
	return object{"success": true, "id": payload["id"], "name": payload["name"]}, nil
}

func (s *Server) mcpToolDeleteProvider(ctx context.Context, in mcpTestProviderInput) (any, error) {
	id := strings.TrimSpace(in.ProviderID)
	if id == "" {
		return nil, errors.New("provider_id 不能为空")
	}
	result, err := s.mcpInternalWrite(ctx, "DELETE", "/api/providers/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	return object{"success": true, "provider_id": id, "result": result}, nil
}
