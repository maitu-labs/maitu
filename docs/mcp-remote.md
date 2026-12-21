# 远程只读 MCP（`/api/mcp` + `mt mcp -remote`）

数据在服务器（如测试机）上，AI 客户端（Claude Code、Antigravity、Cursor 等）在另一台电脑上时，用远程模式接入：

```
AI 客户端 ──stdio──► 本机 mt mcp -remote ──HTTPS + Bearer 令牌──► 服务器 mt serve 的 POST /api/mcp
```

- 本机的 `mt mcp -remote` 只做 stdio 到 HTTP 的转发：**不调用 setup()，不打开、不创建任何本地数据库文件或 data 目录**，本机不需要有数据。
- 服务器端复用 Web AI 副驾同一套 19 个只读工具，不能下单、改配置或删数据。
- 本地 stdio 模式（`mt mcp -db ...`）不受影响，仍可照常使用。

## 1. 签发令牌

在服务器的 Web 界面打开「设置 → AI 投研配置 → MCP 外部客户端接入 → 远程模式」：

1. 填写名称（如“办公室笔记本”）并选择有效期（30 天 / 90 天 / 1 年 / 永不过期）；
2. **重新输入管理员口令**后点「签发只读令牌」；
3. 令牌**只显示这一次**，请立即复制保存。服务端只保存它的 SHA-256 哈希，之后无法再次查看。

令牌的作用域是 `mcp:read`，只能调用 `/api/mcp`，不能登录 Web 界面，也不能调用其他 API。不用的令牌请在同一页面「吊销」，吊销立即生效（之后的请求返回 401）。签发和吊销都会写审计日志。

## 2. 在另一台电脑上配置客户端

把令牌保存到一个只含这一行的文本文件里（Linux/macOS 建议 `chmod 600`；Windows 上记事本保存的 BOM 与 CRLF 会被自动去掉），然后：

```bash
# Claude Code
claude mcp add market-thermometer-remote -- mt mcp -remote https://mt.example.com/api/mcp -token-file /path/to/mt-mcp-token
```

或在 `mcpServers` 配置里用环境变量传令牌：

```json
{
  "mcpServers": {
    "market-thermometer-remote": {
      "command": "mt",
      "args": ["mcp", "-remote", "https://mt.example.com/api/mcp"],
      "env": { "MT_MCP_TOKEN": "<在此粘贴令牌>" }
    }
  }
}
```

设置页的「一键复制」会按当前页面地址生成这两种模板，令牌位置用占位符表示。令牌只能来自 `-token-file` 或环境变量 `MT_MCP_TOKEN`，不接受命令行明文（避免出现在进程列表与 shell 历史里）。

### 地址要求

`-remote` 只接受：

- `https://...`（推荐：服务器前面放 Caddy / Nginx 等 HTTPS 反向代理，或用 `tailscale serve` 提供 HTTPS）；
- 或 `http://` 但主机必须是本机回环地址（`127.0.0.1` / `localhost` / `::1`）。例如先建 SSH 隧道：

  ```bash
  ssh -N -L 8080:127.0.0.1:8080 user@server
  mt mcp -remote http://127.0.0.1:8080/api/mcp -token-file /path/to/mt-mcp-token
  ```

明文 http 指向远程主机会被直接拒绝，以免令牌在网络上明文传输。桥接端**不跟随重定向**（3xx 按错误返回），避免令牌被带到其他地址。

服务器用域名访问时，记得把域名加进 `allowed_hosts`（或 `MT_ALLOWED_HOSTS` / `-allowed-hosts`），否则会因 Host 校验返回 403。

## 3. 服务端行为与限制

| 项目 | 行为 |
|---|---|
| 鉴权 | 只认 `Authorization: Bearer <令牌>`，忽略会话 Cookie；缺失、错误、已吊销、已过期返回 401，缺少 `mcp:read` 作用域返回 403 |
| 跨站请求 | 带跨站 `Origin` 或 `Sec-Fetch-Site: cross-site` 返回 403；不输出任何 CORS 头 |
| 协议 | Streamable HTTP 最小实现：一次 POST 一条 JSON-RPC 消息、一次 JSON 响应；通知返回 202；不支持 batch；`GET /api/mcp`（SSE）返回 405；无会话状态 |
| 限流 | 每个令牌最多 2 个并发请求、每分钟 30 次 `tools/call`（`initialize`、`tools/list` 等不计次），超出返回 429 并带 `Retry-After`；桥接端自身也最多 2 路并发转发 |
| 重型工具 | `run_custom_backtest_preview` 与 `run_multifactor_preview` 另有全局信号量（同一时间只跑 1 个），排队超过 60 秒返回 `isError` 结果 |
| 审计 | 每次 `tools/call` 写审计日志（actor=`mcp`，action=`mcp.call`），只记录令牌编号与名称、工具名、结果和耗时，**不记录任何参数** |
| 存储 | `mt.db` 的 `api_token` 表只存 SHA-256 哈希；Web 下载的脱敏备份会清空该表 |

## 4. 安全提示

- **`get_portfolio_and_sim` 和 `search_research_notes` 会返回私人数据**：前者返回你的组合持仓与模拟盘账户、持仓、成交回放，后者返回你写的研究笔记。拿到令牌的客户端（以及它背后的 AI 模型服务商）都能读到这些内容。只把令牌交给你信任的客户端。
- 工具结果中的新闻、公告、研报等外部文本仍以 `<<<UNTRUSTED … UNTRUSTED>>>` 分隔块返回，客户端应只作数据引用。
- 一台电脑一个令牌，便于单独吊销；令牌泄露时立即在设置页吊销并重新签发。
- 工具调用不计入 Web AI 副驾的每日对话配额，频率由上面的每令牌限流约束。
