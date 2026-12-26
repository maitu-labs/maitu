# AGENTS.md — 脉图投研 Maitu 工程与协作规范

> 本文件面向接手本仓库的编码 Agent（Codex、Claude Code、Antigravity 等）。动手改代码前请先通读本文件与 `README.md`。

---

## 1. 项目概览与核心文档

脉图投研 Maitu 是一个 **Go + React/TypeScript/Vite** 的本地量化投研终端，涵盖 A 股大盘温度计与估值雷达、全市场选股与分钟线看盘、策略库（一个信封、四种引擎：大盘择时 / 条件择时 / 轮动 / 多因子，一句话建策略与 5 项体检，回测与上线以来分开统计的信号表现）、组合优化与 Brinson 归因、A 股模拟盘与强制风控（多策略跟踪，按策略调仓只动自己范围内、归它名下的持仓）、实时新闻与事件日历、加密现货/永续与 Polymarket 分析、Web AI 投研副驾与标准 `mt mcp` 只读服务端。

- 主仓库 `github.com/maitu-labs/maitu`（AGPL-3.0，仅此版本；版权人 Maitu Labs；`docs/plugin-protocol.md`、`docs/plugin-protocol/` 与 `examples/plugins/` 也可按 MIT 使用），官方插件与 SDK 在 `github.com/maitu-labs/maitu-plugins`（MIT），镜像 `ghcr.io/maitu-labs/maitu`。
- 以下名字沿用旧名、**不要改**：Go 模块路径 `market-thermometer`、二进制 `mt`、环境变量 `MT_*`、`data/mt.db` 等数据文件、容器名与 compose 项目名 `market-thermometer`、Cookie `mt_session`。改了会影响已有部署的数据和登录。

### 核心参考文档

1. `README.md`：写给使用者的产品说明，不写开发过程和内部包号；`docs/configuration.md`：环境变量、启动参数与高级选项。
2. `docs/roadmap.md`：平台演进历史、核心与插件边界、交易安全红线。
3. `docs/design.md`：温度计打分模型、数据源口径与回测基线。
4. `docs/plugin-protocol.md`：外部子进程插件 JSON-RPC 2.0 协议规范。
5. `docs/sim.md`：A 股模拟盘撮合与风控口径。
6. `docs/deploy.md`：部署、反向代理与运行参数说明。
7. `docs/polymarket.md` / `docs/import.md`：预测市场模块与外部 CSV 导入规范。
8. `docs/valuation.md`：个股估值（市值、PE(TTM)、PB、股息率）的数据来源与点时口径。
9. `docs/strategy.md`：策略信封、内置策略目录、`/api/strategies` 接口与体检。
10. `docs/architecture.md`：代码分层、大包里的文件分组、依赖边界与例外登记、新代码该放哪里。

### 架构基线

- **三库冷热分层**（`CGO_ENABLED=1` 启用 DuckDB；`CGO_ENABLED=0` 自动回退纯 Go SQLite，文件名不变但实际是 SQLite 格式。发布二进制与 `:latest` / `:vX.Y.Z` / `:nightly` 镜像为 `CGO_ENABLED=0`；正式版的 `:latest-duckdb` / `:vX.Y.Z-duckdb` 和测试机自动部署用的 `:main` / `:sha-<7位>` 镜像由 `Dockerfile.duckdb` 以 `CGO_ENABLED=1` 构建，`.github/scripts/check-no-tpc.sh` 保证里面没有 TPC 组件）：
  - `data/mt.db`（SQLite WAL + 独立只读连接池）：元数据、配置（`app_config`，AI 密钥单独存成其中键为 `ai_secret` 的一行）、策略与监控、模拟盘与风控、新闻、板块、事件、笔记、AI 会话、审计日志。
  - `data/market.duckdb`（DuckDB）：全市场 A 股/ETF 日线（`stock_bar`、`stock_daily_ext`）、宽基与海外指数日线（`index_bar`）、财报与分红（`stock_fundamental`、`stock_cash_dividend`）、加密现货/永续 K 线与衍生品、因子截面快照。
  - `data/tick.duckdb`（DuckDB）：Polymarket 高频盘口与现货快照（`pm_book`、`pm_book_token`、`pm_spot`）。
- **外部子进程插件**：`internal/plugin/ext`（支持进程池并发与 `strategy.run` / `news.fetch` 等方法），示例见 `examples/plugins/`。
- **实时推流底座**：`job.LiveQuoteHub` 经 `GET /api/stream?mux=1&topics=...` 单连接多路复用推送至前端 `StreamHub`。
- **AI 与 MCP 底座**：`internal/ai`（多轮 Tool Calling + SSE 流式）+ `internal/ai/tools`（19 个严格只读本地投研工具，含美股、加密）同时服务 Web 副驾与 `mt mcp`（`internal/mcpserver`）。
- **前端构建产物**：`web/` 通过 `pnpm --dir web build` 输出至 `internal/webui/dist/` 并由 Go `embed` 打入单一二进制。

---

## 2. Git 分段提交规范

> 开发流程：本地只做编译检查；测试、lint、`-race`、打包与部署交给 GitHub Actions；Agent 推送自己的功能分支并开 PR，合并由负责人决定。前端包管理统一用 **pnpm**（仓库只有 `pnpm-lock.yaml`，不要用 npm 安装依赖）。

1. **一任务 / 一功能边界一提交**：
   - 每个独立任务完成并通过本地门禁后立即本地提交，禁止把多个不相关功能攒成一个大提交。
   - 每个提交都必须能通过 `go build ./...` 和 `pnpm --dir web typecheck`。
2. **提交信息格式（Conventional Commits）**：`<type>(<scope>): <concise summary>`（常用 `feat`、`fix`、`refactor`、`perf`、`test`、`docs`、`chore`、`ci`）。
3. **门禁分两层**：
   - **本地门禁（提交前必跑，只做编译检查）**：`gofmt -l ./cmd ./internal` 输出为空、`go build ./...`、`go vet ./...`；改动前端时再跑 `pnpm --dir web typecheck`。本地不跑 `go test`、`pnpm test`、`pnpm lint`，但新增或修改功能时必须同时新增或更新对应测试。
   - **完整门禁（CI）**：由 `.github/workflows/ci.yml` 在 PR 上执行，包括 `CGO_ENABLED=0` 与 `CGO_ENABLED=1` 两种引擎下的 `go test -count=1 ./...`（CGO=1 加 `-race`）、前端 `pnpm --dir web test` / `lint` / `build`（0 error / 0 warning；ECharts 必须整个留在一个分块里，禁止拆散；其余分块规则在 `web/src/chunkGroups.ts`，任一页首屏脚本超过 20 个会构建失败）、gitleaks 密钥扫描（全历史 + 工作树，测试夹具的例外写在 `.gitleaks.toml`，按“规则 + 文件 + 值”精确放行）以及镜像冒烟。**合并前必须全绿。**
4. **远端操作纪律**：
   - Agent 可以 `git push` 自己的功能分支并开 PR；禁止 push `main`，禁止 force push 或改写已有历史，禁止合并 PR，合并由负责人决定；
   - 用户能感受到的变化写进 `CHANGELOG.md` 的“未发布”一段；新增、删除或改名配置项时同步 `config.example.yaml` 和 `docs/configuration.md`；进入发布产物的依赖有变动时重新运行 `node tools/third-party-notices/generate.mjs`；
   - 严禁将 `data/`、`config.yaml`、`mt.exe`、API Key、Webhook、Token、服务器 IP 或个人密钥加入 Git 跟踪。

---

## 3. 工程与安全红线

- **交流语言与风格**：中文沟通；遵守 KISS、渐进式推进、先验证再扩展。
- **免费数据源优先**：优先使用免费公开数据源与本地计算；引入付费接口或重量级外部依赖前先征得用户同意。
- **严禁运行闭源 `stockdb`**：绝不替用户启动 `stockdb` 的 exe/pyd；对 `stockdb` 严禁发 `k1=*` 全市场查询。
- **安全与密钥红线**：
  - AI 密钥、登录口令哈希、Webhook 与 Token 严禁出现在日志、API 响应、前端代码或文档中；
  - 新闻、公告、研报、互动问答与 AI 回复一律视为不可信内容：进模型前做分隔块隔离，前端禁止 `dangerouslySetInnerHTML`，外链仅放行 `http/https`。
- **交易安全红线**：所有模拟盘下单/跟单必须经核心 `sim.Checkers` 强制风控校验（不可绕过）；AI 与 MCP 工具严格保持只读；未经用户明确授权不得开启实盘自动下单。

---

## 4. 已知数据源与存储注意事项

1. **DuckDB 需要 CGO**：启用 DuckDB 时保持 `CGO_ENABLED=1`；同时不能由两个进程同时写入同一 DuckDB 文件。
2. **`pm_market` 表兼容性**：历史库中 `pm_market` 为 `WITHOUT ROWID`，查询中不得引用 `rowid`。
3. **中证官网 `csindex` 接口**：`index-perf` 的 `endDate` 按左闭右开截断，请求须传 `to + 1 天` 并在本地按 `to` 裁剪；高频易触发 403，必须经 `datasource.PaceCSIndex` 限速，403 不入缓存。`startDate` 落在非交易日时接口会多回一行日期为 `startDate`、其余字段等于下一个交易日的“回显行”，由 `csindex.ParsePerf` 剔除，不要绕过它直接解析。
4. **东财与腾讯接口特性**：东财请求统一走进程级限速与 10 分钟冷却短路；腾讯分钟线与实时报价中科创板（`688`/`689`）成交量单位为股、其余板块为手，已统一换算为股。
5. **`stock_daily_ext` 防御性 OHLC**：读取高低价时保持防御性夹紧（`high = max(high, open, close)`、`low = min(low, open, close)`）。
6. **SQL 必须两种引擎都能跑**：`CGO_ENABLED=0` 时分析库（`market.duckdb` / `tick.duckdb`）走纯 Go SQLite 回退，DuckDB 专有语法（如 `QUALIFY`、`isfinite`、`VAR_POP`、`arg_max`、`greatest`、派生表列别名）在回退模式下会直接报错。写分析库 SQL 时只用两种引擎都支持的语法，或者按 `store.AnalyticalEngine` 分支（参考 `internal/store/ext.go`）。CI 会在 CGO=0 和 CGO=1 下分别测试。`stock_bar`、`stock_daily_ext` 的主键是 `(code, d)`：只给日期、不给代码的查询在 SQLite 上要读完一千多万行，磁盘慢时几十秒，用 `dialect.go` 的 `sqlByCode` / `sqlEdgeDay` 写；日线的最早、最晚日期用 `barDays`。普通版的行情库读取走只读连接池 `duckRead`，事务内的读取用 `tx`。
7. **两种引擎的数据文件互不兼容**：CGO=0 写出的 `market.duckdb` / `tick.duckdb` 实际是 SQLite 文件，格式与 DuckDB 文件不同。CGO=1 版启动时遇到 SQLite 文件会先备份为 `*.sqlite-fallback.bak` 再自动转换（`internal/store/engine_file.go`）；CGO=0 版遇到 DuckDB 文件直接拒绝启动。切换构建模式前先备份整个数据目录。
8. **数据结构版本号**：`internal/store/schema_version.go` 的 `SchemaVersion` 记在 `mt.db` 的 `meta` 表，三个库共用一个；库的版本更高时程序拒绝启动。改动会让上一版程序读错或写坏数据时（删改表或列、改主键或约束、改字段含义或单位、一次性改写数据）必须加 1；只新增表或可空列不用加。建表语句或迁移名单变了，`TestSchemaFingerprint` 会失败并说明怎么改；它看不到迁移函数内部的改动，那部分要自己判断。加过 1 并部署过的 PR 不能直接 revert，见 `docs/deploy.md` 第 6 节。
