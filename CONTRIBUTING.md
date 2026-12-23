# 参与开发

欢迎提问题、改文档、修 bug。打算加新功能或改动较大时，先开一个 issue 说说想法，免得白做。

## 提问题

用 [issue 模板](https://github.com/maitu-labs/maitu/issues/new/choose)。截图和日志里不要带口令、密钥、机器人地址、服务器地址和真实持仓。安全漏洞走 [SECURITY.md](SECURITY.md)，不要公开发。

## 本地开发

需要 Go（版本见 `go.mod`）、Node.js 24 和 pnpm。用 DuckDB 引擎还需要 C 编译器。

```bash
# 前端：构建后会嵌进程序
pnpm --dir web install
pnpm --dir web build

# 后端：CGO_ENABLED=0 是 SQLite 引擎，CGO_ENABLED=1 是 DuckDB 引擎
CGO_ENABLED=0 go build -o mt ./cmd/mt
./mt serve
```

改前端时，另开一个终端运行 `pnpm --dir web dev`，它会把接口请求转给本机的 `mt serve`。

代码怎么分层、新代码放哪里，见 [docs/architecture.md](docs/architecture.md)。

## 提交前

```bash
gofmt -l ./cmd ./internal     # 应当没有输出
go build ./... && go vet ./...
pnpm --dir web typecheck      # 改了前端时
```

- 新增或修改功能时，同时写测试。
- 完整的测试由 GitHub Actions 在 PR 上跑：两种引擎各跑一遍 Go 测试，再加前端测试、lint、构建、密钥扫描和镜像启动检查。想在本地跑：`go test ./...`、`pnpm --dir web test`、`pnpm --dir web lint`。
- 分析库的 SQL 要在 SQLite 和 DuckDB 上都能跑。
- 一个 PR 只做一件事。提交信息用 `类型(范围): 说明`，例如 `fix(watch): 停牌的股票不再显示“交易中”`。类型常用 `feat`、`fix`、`docs`、`refactor`、`test`、`chore`。
- 界面文字用大白话，写给不懂技术的人看。

## 不会接受的改动

- 绕过模拟盘风控，或者让 AI、MCP 能下单、改设置。
- 把密钥、口令、令牌写进日志、接口响应或前端。
- 把新闻、公告、AI 回复当作可信内容直接渲染成网页代码。
- 提高对数据源的请求频率，或者绕过限速。
- 引入收费接口或闭源组件作为必需依赖。

更细的规则见 [AGENTS.md](AGENTS.md)，它同时也是给编码助手看的说明。

## 写插件

插件在单独的仓库：[maitu-labs/maitu-plugins](https://github.com/maitu-labs/maitu-plugins)，里面有 Go SDK 和模板。协议见 [docs/plugin-protocol.md](docs/plugin-protocol.md)。

## 许可证

提交代码即表示你有权提交这些内容，并同意按本仓库的 [AGPL-3.0](LICENSE) 发布；其中 `docs/plugin-protocol.md`、`docs/plugin-protocol/` 和 `examples/plugins/` 的内容同时按 MIT 发布。新增或升级了会进入发布产物的依赖时，重新生成第三方清单：

```bash
node tools/third-party-notices/generate.mjs
```
