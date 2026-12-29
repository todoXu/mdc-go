# MCP 接入

mdc-go 内置 MCP 服务，支持通过 Streamable HTTP 让 AI 客户端查询日志、诊断刮削任务、查看或修改配置和刮削数据。

## 启用

1. 打开 Web 页面，进入「设置 → MCP」。
2. 打开「启用 MCP 服务」。
3. 点击「重新生成」生成 Token，或填入 16～512 个可见 ASCII 字符的 Token。
4. 如需 AI 修改配置、修改刮削数据、删除记录或管理数据源，打开「允许 AI 修改和删除」。
5. 保存后立即生效，无需重启程序。

MCP 与 Web 共用监听地址和端口，端点路径固定为 `/mcp`：

- 本机访问：`http://127.0.0.1:19208/mcp`
- Docker：使用宿主机的访问地址和映射端口，例如 `http://192.168.1.10:19208/mcp`
- 反向代理：例如 `https://mdc.example.com/mcp`，反向代理需将 `/mcp` 一并转发到容器或程序的 19208 端口

页面上的服务端点根据当前浏览器地址生成，因此 Docker 部署时显示的就是宿主机访问地址和端口。AI 客户端需要与带 Token 的请求头方式连接。

## 客户端配置示例

```json
{
  "mcpServers": {
    "mdc-go": {
      "url": "http://127.0.0.1:19208/mcp",
      "headers": {
        "Authorization": "Bearer <token>"
      }
    }
  }
}
```

不同 MCP 客户端的配置字段可能略有不同，核心是 Streamable HTTP 地址和 `Authorization: Bearer <token>` 请求头。

## 工具

### 只读工具

| 工具 | 说明 |
| --- | --- |
| `mdc_get_overview` | 服务概览：版本、队列、监控、数据库、批量任务、日志状态和 MCP 权限 |
| `mdc_list_scrape_jobs` | 按状态、番号、关键词、监控目录、来源分页查询刮削记录 |
| `mdc_get_scrape_job` | 单条刮削记录的元数据、阶段日志、数据源结果与错误 |
| `mdc_query_logs` | 查询当前进程内存中的最近日志，可按级别、关键词、时间筛选 |
| `mdc_get_config` | 读取配置段；密钥字段返回 `<redacted>` |
| `mdc_list_providers` | 查看数据源及其配置摘要，不返回 Cookies 等凭证 |
| `mdc_diagnose_scrape_job` | 汇总单条任务的文件、日志、监控目录和数据源状态 |
| `mdc_get_bulk_status` | 查看当前批量任务进度 |

### 修改工具（需要开启「允许 AI 修改和删除」）

| 工具 | 说明 |
| --- | --- |
| `mdc_update_config` | 修改配置段（不允许 `user` 和 `mcp`） |
| `mdc_edit_scrape_metadata` | 修改单条记录的元数据，复用现有编辑流程 |
| `mdc_retry_scrape_job` | 重试一条任务 |
| `mdc_stop_scrape_job` | 停止一条任务 |
| `mdc_request_scan` | 立即触发一次监控扫描 |
| `mdc_test_provider` | 测试数据源连接 |
| `mdc_batch_delete_scrape_jobs` | 批量删除记录；`delete_media=true` 时同时删除源视频、NFO、图片等本地文件 |
| `mdc_update_provider_config` | 部分更新数据源配置，包括 Cookies |
| `mdc_install_provider` | 通过 Base64 ZIP 安装数据源插件 |
| `mdc_delete_provider` | 删除用户安装的数据源插件及其配置 |

## 配置

配置保存在 `data/config.json` 的 `mcp` 段：

```json
"mcp": {
  "enabled": false,
  "token": "",
  "allow_write": false
}
```

- `enabled`：是否开放 `/mcp`。
- `token`：客户端请求使用的 Bearer Token。
- `allow_write`：是否允许修改类工具。关闭时只读工具可用，修改类工具会返回未启用错误。

## 审计与脱敏

- 工具调用写入 `data/mcp-audit.jsonl`，记录工具名、脱敏后的参数、成功状态和耗时；单文件超过 5 MB 时轮转为 `.1`。
- 配置读取、数据源列表、日志、任务详情等输出会隐藏配置密钥、数据源 Cookies 和已配置的 Token/API Key。
- 安装插件时 `zip_base64` 内容不写入审计日志，只记录长度。

## 注意事项

- MCP 使用独立 Token 鉴权，与 Web 登录会话无关。Web 页面使用站点唯一的登录账户，登录保护开启后，MCP 仍通过 `Authorization: Bearer <token>` 访问。
- 日志工具目前读取当前进程内存中的最近 5000 条日志；如需保留历史日志，请在设置中开启本地日志文件。
- 插件安装和运行不再限制 ZIP 或脚本大小，但仍要求 ZIP 只包含 `plugin.json` 和 `main.js`，并校验目录结构、清单和脚本语法。插件脚本会运行在程序的 JavaScript 运行时中，只应安装可信来源的插件。
- 当前 Web 页面本身尚未实现登录；任何人只要能打开 Web 页面就能看到 MCP Token 并修改设置。通过公网使用前，请先完成 Web 登录或在外层反向代理增加鉴权。
