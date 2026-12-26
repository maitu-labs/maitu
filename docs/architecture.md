# 代码结构

写给第一次看这个仓库的人：代码分几层、每个大包里有什么、哪些依赖不允许、新代码该放哪里。
功能和用法看 [README](../README.md)，打分口径看 [design.md](design.md)，协作规范看 [AGENTS.md](../AGENTS.md)。

## 1. 总图

整个程序是一个 Go 二进制 `mt`：后端、调度任务、内嵌的前端页面都在里面。箭头表示“依赖”，只画主要的几条。

```mermaid
flowchart TB
    subgraph FE["web/src（React，构建后嵌进二进制）"]
        Pages["页面<br/>pages/ 和 settings/"]
        Shared["公共部分<br/>ui/ · hooks/ · charts/ · kline/"]
        Client["接口客户端<br/>api/"]
        Pages --> Shared
        Pages --> Client
    end

    CMD["cmd/mt<br/>装配入口：命令行、启动、把各部分接起来"]
    WEB["internal/web<br/>HTTP 接口、登录、SSE 推送"]
    JOB["internal/job<br/>定时同步、打分、实时行情、告警"]
    AI["internal/ai/* · internal/mcpserver<br/>AI 解读、只读工具、MCP"]
    BIZ["业务包（只做计算）<br/>engine · backtest · sim · screen · valuation · indicator …"]
    STORE["internal/store<br/>唯一写 SQL 的地方"]
    DS["internal/datasource<br/>标准类型、限速、缓存"]
    UP["internal/datasource/*<br/>每个上游一个包"]
    PLUG["internal/plugin/*<br/>外部插件：清单、进程、安装"]
    DB[("mt.db<br/>market.duckdb<br/>tick.duckdb")]

    Client -->|"HTTP / SSE"| WEB
    CMD --> WEB
    CMD --> JOB
    WEB --> JOB
    WEB --> AI
    WEB --> BIZ
    WEB --> STORE
    JOB --> STORE
    JOB --> BIZ
    JOB --> UP
    JOB --> PLUG
    STORE --> BIZ
    STORE --> DB
    BIZ --> DS
    UP --> DS
```

一条数据怎么走，以首页的温度为例：

1. `internal/job` 的定时任务从上游拿到指数、估值等数据，存进 `internal/store`；
2. `internal/job/score.go` 读出这些数据，经 `internal/strategy/thermometer` 交给 `internal/engine` 算分（纯计算，不碰数据库），再把结果存回去；
3. 打开首页时，`web/src/pages/today/TodayPage.tsx` 调用 `api.homeBundle()`（定义在 `web/src/api/endpoints.ts`），用一个请求 `GET /api/home/bundle` 取齐首屏数据；
4. `internal/web/home_bundle.go` 逐项调用各接口的处理函数，其中 `overview` 一项由 `internal/web/scores.go` 从 `internal/store` 读出打分结果；
5. `TodayPage.tsx` 把这一项交给 `web/src/pages/today/PositionPanel.tsx` 显示。这一项没取到时，页面会单独请求 `GET /api/overview?recent=60`（`api.overviewRecent(60)`）。

研究页 `web/src/pages/research/ValuationPage.tsx` 直接调 `api.overview()`，后端是 `scores.go` 里的同一个处理函数，只是走势取近 250 个交易日，首页只取 60 个。

## 2. 顶层目录

| 目录 | 内容 |
| --- | --- |
| `cmd/mt` | 程序入口。每个子命令一个文件（`serve_cmd.go`、`plugin_cmd.go` 等），`runtime_*.go` 把数据源、行情、新闻接起来 |
| `internal` | 后端全部代码，见第 3、4 节 |
| `web` | 前端，见第 5 节 |
| `docs` | 文档；`docs/plugin-protocol/schema/` 是插件协议的 JSON Schema，以它为准 |
| `examples/plugins` | Python 插件示例和单文件 SDK |
| `tools` | 开发、验收和仓库维护用的脚本、假插件，不进发布的程序。其中的 Go 程序各自独立：`repo-cleanup`（清理已合并的分支和工作区）不依赖任何内部包，假插件只借用业务包里的市场定义 |
| `deploy` | 部署、备份脚本 |

## 3. 后端分层

| 层 | 包 | 做什么 |
| --- | --- | --- |
| 装配入口 | `cmd/mt` | 只有它可以依赖所有包 |
| 接口层 | `internal/web` | 解析请求、检查登录、调用下层、返回 JSON |
| 任务层 | `internal/job` | 定时同步、打分、实时推流、告警；接口层和命令行共用 |
| AI | `internal/ai`（模型客户端）、`ai/facts`（事实包和引用核对）、`ai/insight`（页面上的 AI 解读）、`ai/tools`（只读工具） | 模型调用；工具全部只读 |
| MCP | `internal/mcpserver` | 把 `ai/tools` 的只读工具提供给外部 AI 客户端 |
| 存储层 | `internal/store` | 建表、迁移、全部 SQL |
| 存储测试夹具 | `internal/store/storetest` | 只给测试用：复制一份迁移好的空库再打开，正式代码不许依赖 |
| 带存储的服务包 | `internal/pmtrade`、`internal/derived`、`internal/derived/ma200`、`internal/importer` | 小块独立功能，直接读写存储 |
| 插件 | `internal/plugin`（清单、注册表）← `plugin/ext`（进程、协议）← `plugin/market`（插件源、安装、验签） | 外部插件的宿主 |
| 业务包 | 见下表 | 只做计算，输入输出都是参数 |
| 行情引擎 | `internal/quote`、`internal/quote/probe` | A 股盘中行情，自己连行情服务器 |
| 数据源公共层 | `internal/datasource` | 标准类型、限速、缓存、数据源注册 |
| 上游适配 | `internal/datasource/<厂商>` | 每个包只管一个上游，把它的格式转成标准类型 |
| 基础包 | `internal/config`、`internal/notify` 和各推送渠道、`internal/webui`（内嵌前端）、`internal/ws` | 各层共用 |

业务包：

| 方面 | 包 |
| --- | --- |
| 温度计与择时 | `engine`（打分）、`market`（市场定义和交易日历）、`breadth`（市场广度）、`strategy`、`strategy/registry`（策略注册表）、`strategy/thermometer` |
| 指标与回测 | `indicator`、`indicator/readbar`（K 线读盘）、`backtest`、`perf`（年化与风险指标） |
| 选股、估值、组合 | `screen`（选股条件）、`valuation`、`portfolio` |
| 模拟盘 | `sim`（撮合和风控；所有下单都要过 `sim.Checkers`） |
| 预测市场 | `pmsim`、`pmstrat`、`pmarb`、`pmeval` |
| 数据质量与诊断 | `quality`、`doctor` |
| 数字写法 | `numfmt`（告警提示、风控原因里给人看的数字） |

## 4. 三个大包里的分组

`internal/web`、`internal/job`、`internal/store` 文件很多，没有再拆子包，而是**用文件名前缀分组**。
找代码时先按下表定位；加新文件时用所在组的前缀（表里 `x*` 表示以 `x` 开头的文件）。

### 4.1 `internal/web`：HTTP 接口

路由集中登记在 `routes.go`，少数几条写在别处：`home_situations`、`mcp_remote`，以及 `server.go` 里的健康检查、登录状态和 `/api/` 的挂载。处理函数是 `*Server` 的方法。

| 组 | 文件 |
| --- | --- |
| 服务外壳 | `server`、`routes`、`bootstrap`（外壳首屏数据）、`stream`（SSE）、`jobs_stream`、`init`、`onboarding`、`version`、`http_helpers`、`flight`、`api_gzip`、`static_gzip` |
| 登录与审计 | `auth*`、`login_*`（来源限制、登录设备标识、失败汇总）、`password_*`（校验排队、新口令规则）、`audit` |
| 设置与系统 | `config*`、`plugin*`、`notify*`、`alerts`、`mcp_remote`、`workspace`、`storage` |
| 数据健康 | `data_*`、`quality`、`source_health` |
| 首页今日 | `home*`、`industry_heat`、`global_market`、`market_status`、`market_breadth` |
| 温度计与估值雷达 | `scores`、`overview_cache`、`radar`、`erp`、`temperature_lab`、`style_compass`、`model_health` |
| A 股看盘 | `intraday`、`minute_day*`（历史分时，含美股）、`quote_*`、`readbar`、`plan`、`security_fundamentals`、`research_data`、`secnames`、`boards`、`tdx`、`holdings_live` |
| 云图 | `market_cloud*` |
| 选股、因子研究 | `screener*`、`factor_research` |
| 策略与回测 | `strategies`、`strategy_*`、`backtest*`、`custom_strategy`、`multifactor`、`combo`、`track_*` |
| 组合、基金、模拟盘 | `portfolio`、`funds`、`sim*` |
| 资讯、日历、笔记 | `news*`、`calendar`、`events_sync`、`research_brief`、`notes` |
| AI | `ai*`（配置、对话、工作流、工具的后端实现）、`insight_*`（各页面的 AI 解读） |
| 美股 | `us_*`、`securities_us`；`overview`（“概况”，美股和加密共用） |
| 加密 | `crypto*` |
| 预测市场 | `polymarket*`、`pm_*`、`pmsim` |

### 4.2 `internal/job`：任务、推流、告警

长期运行的状态大多挂在 `*Runner` 上。

| 组 | 文件 |
| --- | --- |
| 任务框架与打分 | `sync`、`sync_fast`、`schedule`、`lifecycle`、`runtime`、`init`、`inputs`（打分前检查输入）、`score`、`params_migrate` |
| A 股基础数据 | `names`、`name_keeper`、`calendar_sync`、`ext`、`ohlc_backfill`、`crosscheck_points`、`breadth`、`fundamental`、`valuation`、`funds`、`factor_rank_sync`、`event_sync`、`research_data`、`ths_sync` |
| 指数与利率 | `index_*`、`pe_sources`、`riskfree`、`style_compass` |
| 通达信 | `tdx_*`（板块、资金流、盘中异动、盘后包）、`unusual_text` |
| 数据健康 | `data_health`、`quality`、`source_health` |
| 实时推流 | `livehub*`、`liveexchange` |
| 首页 | `home_*` |
| 告警与推送 | `alerts*`、`notify`、`news_push` |
| 资讯 | `news`、`news_llm` |
| 策略、回测、组合 | `strategy_*`、`custom_strategy`、`multifactor`、`rotation`、`combo`、`portfolio`、`track_record*`、`compute_gate`（吃内存的全市场计算排队） |
| 模拟盘 | `sim*`、`follow_hold`（分数不全时先不出跟随提案） |
| 美股 | `us_*` |
| 加密 | `crypto*`、`custom_crypto` |
| 预测市场 | `polymarket`、`pm*` |

### 4.3 `internal/store`：存储

三个库文件：`mt.db` 放配置、策略、模拟盘、新闻等；`market.duckdb` 放行情、估值、财报；`tick.duckdb` 放预测市场盘口。
分析库的 SQL 要能同时在 DuckDB 和 SQLite 上跑，见 [AGENTS.md](../AGENTS.md) 第 4 节第 6 条。

| 组 | 文件 |
| --- | --- |
| 打开、迁移、引擎差异 | `store`（建表和迁移列表）、`dialect`、`duck_*`、`engine_file`、`migrate_duck`、`migration_backups`、`bulk`、`storage_ops`、`doctor`、`backup_redact`、`ping`（探活）、`bar_days`（日线最早、最晚日期）、`clustered`（普通版大表的聚簇存放与改造） |
| 配置与系统 | `appconfig`、`login_device`、`api_token`、`audit`、`notify`、`onboarding`、`plugins`、`workspace*` |
| A 股证券与行情 | `securities`、`pinyin`、`ext`、`stock_returns`、`dividend_adjust`、`ohlc_gaps`、`minute_day`、`tdx_pack`、`trade_calendar`、`home_amount`、`breadth`、`market_breadth` |
| 指数、行业、市值 | `index_*`、`industry_tree`、`boards`、`market_caps`、`cloud_share` |
| 打分、估值、因子、基金 | `scores`、`fundamental`、`valuation`、`factor_*`、`funds` |
| 数据质量 | `quality`、`consistency`、`data_freshness`、`source_health` |
| 选股与自选 | `screener*`、`stockwatch`、`preset_screen`（内置方案回测的逐期筛选结果） |
| 普通版的全市场扫描 | `sqlite_scan`（名额、前后台让路、与 SQLite 逐位一致的求和）、`sqlite_market`（各条查询的逐只取数；DuckDB 用的原 SQL 在调用处，函数名以 `SQL` 结尾） |
| 策略与信号 | `strategy`、`custom_strategy`、`multifactor`、`signal_*`、`sufficiency` |
| 组合与模拟盘 | `portfolio`、`sim*`、`risk_map` |
| 告警 | `alerts`、`composite_alerts` |
| 资讯与研究 | `news*`、`corporate_events`、`ths`、`research_brief`、`notes` |
| AI | `ai_*` |
| 美股 | `intl*`、`market_calendar` |
| 加密 | `crypto*` |
| 预测市场 | `polymarket`、`pm*`、`markers`（图表上的模拟成交标记） |

## 5. 前端 `web/src`

页面都在 `pages/<区>/` 下（设置页例外，在 `settings/`）。根目录只留外壳，以及多个页面共用的组件和纯计算。

| 目录 | 内容 |
| --- | --- |
| `App.tsx`、`main.tsx` | 外壳和路由；页面都用 `lazy()` 按需加载 |
| 根目录其余文件 | 多处共用的部分：导航和路由（`navigationModel.ts`、`routePreload.ts`）、构建分块和首屏早取的地址（`chunkGroups.ts`、`earlyRequests.ts`）、命令面板（`CommandPalette.tsx`、`palette*.ts`）、告警（`PriceAlerts.tsx`、`alert*.ts`）、资讯状态（`newsStore.tsx`、`notify*.ts`）、报价和数字写法（`quoteChange.ts`、`fmt.ts`）、主题和图表底座（`theme.tsx`、`EChart.tsx`）等 |
| `pages/<区>/` | 页面，以及只有这个区用的组件、模型、样式和测试，见下表 |
| `ui/` | 各页共用的组件 |
| `hooks/` | 共用 hook 和它们背后的缓存、推流连接 |
| `api/` | 接口客户端：`endpoints.ts` 是全部接口；类型按领域放在 `types/<领域>.ts`，`types.ts` 只做转出。其他地方从 `src/api.ts` 引入 |
| `charts/`、`kline/` | 分时图、K 线图 |
| `settings/` | 设置页，以及别处也用的设置项组件（`SettingInfo.tsx`、`useInstant.ts` 等） |
| `screener/` | 选股页的几块组件和模型；一句话选股、实时报价的模型别处也用。页面本身在 `pages/screener/` |
| `onboarding/`、`help/` | 上手引导、帮助文字 |

页面区：

| 区 | 内容 |
| --- | --- |
| `today` | 首页 |
| `watch`、`us`、`crypto` | A 股看盘、美股、加密 |
| `cloud`、`screener`、`research` | 云图；选股；估值、历史走势、因子研究 |
| `strategy` | 策略：信号总览、策略库 `library/`、编辑 `edit/`、一句话建策略 `draft/`，各引擎的回测界面 `backtest/` |
| `portfolio` | 组合与模拟盘（两者共用持仓表和分段切换，所以在一个区） |
| `news`、`notes` | 资讯与事件日历；研究笔记 |
| `predict` | 预测市场和预测模拟盘 |
| `data`、`plugins`、`login` | 数据健康；插件；登录 |

约定：计算写在 `*Model.ts` 里，不依赖 React，旁边放同名的 `*.test.mjs`；组件只管显示。

## 6. 边界规则

规则由 CI 检查，违反时 PR 不能合并，失败信息会写明是哪个文件、为什么不行。

### 6.1 后端：`internal/archtest`

`rules_test.go` 是一张表：每个包属于哪一层，每层能依赖哪些层，没写的都不许。主要的几条：

- **`internal/web` 只有 `cmd/mt` 能依赖；`internal/job` 只有 `cmd/mt` 和 `internal/web` 能依赖。**
- **业务包只依赖业务包、`internal/datasource` 和 `internal/plugin`**，不碰存储、任务、接口和插件进程。这样回测、任务、接口才能用同一份计算。
- **只有 `internal/store` 写 SQL。** 别的包可以 import `database/sql`，但只能用 `sql.ErrNoRows` 判断“没有这一行”。数据库驱动也只有它能 import。
- **`internal/web` 不直接依赖具体上游**（`internal/datasource/<厂商>`、通达信协议库 `gotdx`）。
- **上游适配包之间互不依赖。**
- **`internal/mcpserver` 只依赖 `ai/tools`；`ai/tools` 够不着存储、任务和下单接口。** 这是“AI 严格只读”的代码保证。
- **插件的方向是 `plugin/market` → `plugin/ext` → `plugin`**，`plugin` 不依赖任何内部包。

只检查直接 import，不检查间接依赖；也不检查测试文件，因为测试为了造数据可以依赖更多包。

### 6.2 前端：ESLint 规则 `local/layer-boundaries`

规则在 `web/eslint-rules/layer-boundaries.js`：

- **`ui/` 不 import `api` 和 `pages/`**：公共组件的数据由页面传进来。
- **`pages/A/` 不 import `pages/B/`**：要共用的部分移到 `ui/`、`hooks/` 或 `src` 下的公共模块。

整句的 `import type { X } from '…'` 不受限制，因为它在编译后就没有了。写成 `import { type X } from '…'` 仍算越界：编译后会留下一条空的 import。

规则只认相对路径。以后引入 `@/…` 这类路径别名时，要同时扩这条规则，否则它会整体失效而不报错。

**请求只从 `api/` 发出。** 普通接口用 `api.*`，流式响应这类 `api.*` 做不到的用 `api/rawRequest.ts`，实时推流用 `hooks/streamHub.ts`。
规则 `local/direct-requests` 按语法树数 `fetch`、`EventSource`、`XMLHttpRequest`、`WebSocket`、`sendBeacon` 的每一处使用，和 `web/eslint-rules/direct-request-sites.js` 里登记的处数比，多了、少了、没登记都会失败。登记时写明不走统一客户端的原因；`fetch` 只能登记在 `src/api/` 和 `index.html`。
`src/` 下的由 Lint 步骤检查，`index.html` 和“登记的文件还在不在”由 Test 步骤检查。测试文件不查；先把 `window` 存成别的变量再取用的写法查不出来。

另外 `web/eslint.config.js` 里还有几条更早的规则，例如 ECharts 只能经 `src/echarts.ts` 引入、AI 界面不能调用下单接口。

### 6.3 例外

现在的代码里有一些不符合规则的 import，逐条登记在例外表里，每条写了原因：

- 后端：`internal/archtest/rules_test.go` 的 `exceptions`，主要是 `internal/web` 里直接用到具体上游的文件；
- 前端：`web/eslint-rules/layer-exceptions.js`，主要是自己取数的 `ui/` 组件，以及美股、看盘、云图、首页之间的复用。

例外表只减不增：

- 改代码时去掉了某条越界 import，就把对应的例外删掉。忘了删，CI 会提示这条已经失效。
- 新代码不要加例外。先看第 7 节有没有合适的位置；确实没有，在 PR 说明里写清理由再加。

还有两处规则没有管到，知道即可：`charts/TimeShareChart.tsx` 用了 `pages/watch` 的计算，`settings/NotifyGroup.tsx` 用了 `pages/news` 的组件。

根目录的 `PriceAlerts.tsx`（`ui/MessageCenter.tsx` 在用）和 `JobStatusPill.tsx`（`ui/StatusCapsule.tsx` 在用）不要搬进 `pages/`：
一搬就变成 `ui/` 依赖 `pages/`。要搬就先把共用的部分放到 `ui/` 或 `hooks/`。

### 6.4 检查失败时看哪里

| 检查 | CI 任务 | 对应的命令 |
| --- | --- | --- |
| 后端边界 | `Go · portable`、`Go · duckdb` | `go test ./internal/archtest` |
| 前端边界、`src/` 下的直接请求 | `Web` 的 Lint 步骤 | `pnpm --dir web lint` |
| 前端例外指向的文件还在不在、`index.html` 的直接请求 | `Web` 的 Test 步骤 | `pnpm --dir web test` |

按 [AGENTS.md](../AGENTS.md) 的约定，测试和 lint 由 CI 跑，本地只做编译检查。

## 7. 新代码放哪里

| 要做的事 | 放在哪里 |
| --- | --- |
| 接一个新的上游 | 先考虑写成外部插件，见 [plugin-protocol.md](plugin-protocol.md)。要内置就新建 `internal/datasource/<厂商>/`，只做请求和格式转换，返回 `internal/datasource` 的标准类型 |
| 定时拉数据、后台任务 | `internal/job/<组>_*.go` |
| 一个计算（指标、打分、统计） | 对应的业务包，写成纯函数；没有合适的包就新建 `internal/<名字>/` |
| 新表、新查询 | `internal/store/<组>_*.go`；新表在 `store.go` 的迁移列表里加一项，要能重复执行，两种引擎都要能跑 |
| 要开库的测试 | 用 `storetest.Open(t, 路径, store.Open)`：从零建库在 `-race` 下约 1 秒，复制迁移好的空库约 0.1 秒。只有测建库、迁移、版本号、文件格式的测试才直接调 `store.Open` |
| 新接口 | `internal/web/<组>_*.go`，在 `routes.go` 登记；前端在 `api/endpoints.ts` 加函数，在 `api/types/<领域>.ts` 加类型 |
| 接口需要的上游数据 | 在 `internal/job` 取好存库，或在 `internal/job` 提供按需拉取的函数，接口层只调用它 |
| 给 AI 和 MCP 加工具 | `internal/ai/tools/catalog.go` 声明，`internal/web/ai_tools*.go` 实现；只能读 |
| 模拟盘规则 | `internal/sim`；任何下单入口都要经过 `sim.Checkers` |
| 新的推送渠道 | `internal/notify/<渠道>/` |
| 新的命令行子命令 | `cmd/mt/<名字>_cmd.go` |
| 新页面 | `web/src/pages/<区>/`，在 `App.tsx` 用 `lazy()` 挂上，在 `routePreload.ts` 加一行预加载；首个数据请求地址固定的，写进 `earlyRequests.ts` 就会在页面代码到达前先发；不要往 `web/src` 根目录加页面 |
| 两个页面都要用的东西 | 组件放 `ui/`，取数和状态放 `hooks/`，纯计算放 `src` 下的公共 `.ts` 文件 |

新建 Go 包时要在 `internal/archtest/rules_test.go` 里给它选一层，否则测试会失败。拿不准时先按业务包写：它限制最严，以后放宽容易。
