# Market Thermometer（脉图投研）

> **本地优先（Local-First）、单二进制零外部运维依赖的全栈量化投研与 AI 副驾终端**  
> 基于 **Go + DuckDB / SQLite + React 19 / TypeScript / Vite** 构建，集 A 股大盘温度计、全市场选股与看盘、多策略与多因子截面回测、组合归因与模拟交易、实时新闻与复合告警、加密现货/永续与预测市场分析、以及 **Web AI 投研副驾 + 标准 MCP 只读服务端**于一体。

---

## 核心特性

### 1. A 股大盘择时与估值雷达
- **市场温度计**：以沪深 300 股债利差（ERP = `1/PE(T-1) − Y10(T-1)`）为核心估值锚，叠加换手率、融资占比、MA200 市场广度与双周期 RSI 四维择时状态机，白盒展示每日推导公式与分层目标仓位。
- **参数网格（原温度计实验室，在策略库“高级工具”里）**：支持参数网格搜索、Walk-Forward 样本外滚动检验、二维参数热力图、维度消融与扰动稳健性检验。
- **多宽基估值雷达与跨市场对比**：覆盖沪深 300 / 300 全收益 / 中证 500 / 中证 1000 / 中证红利 / 科创 50、风格比价、行业 ETF 热度以及美港股与宏观利率（社融 / PMI / LPR / 中债收益率曲线）。

### 2. 全市场选股、看盘与深度数据
- **本地秒级选股器**：基于 DuckDB 六因子综合秩分位（估值 / PB / 质量 / 红利 / 成长 / 低波 / 动量）、近 5 年 PE/PB 历史分位与通达信行业/概念板块筛选（含行业内估值分位），支持单日历史截面后验与月度因子 Rank IC / IR / 五分位分层研究。
- **三栏看盘工作区**：日线（前后复权）与 `1m`–`60m` 分钟线、五档盘口、SSE 实时报价、K 线与估值联动、模拟成交与重要新闻打点，支持 ECharts / Lightweight Charts 切换与左拖无感回溯。
- **个股深度研究扩展**：纯本地计算**筹码分布（CYQ）**，按需拉取研报与机构一致预期（东财 + 新浪备胎）、投资者互动问答（深市互动易 / 沪市上证 e 互动）、巨潮公告与龙虎榜（含官方备胎）。
- **多源数据底座**：纯 Go 原生直连免费公开数据源（通达信行情/MAC 板块/官网 HTTP 盘后包、腾讯、中证、深交所官方交易日历、东财、新浪、财联社、巨潮等），统一限速、熔断与源健康观测。

### 3. 策略库、组合优化与模拟交易
- **策略库**（顶栏“策略”，[docs/strategy.md](docs/strategy.md)）：内置策略、你建的和 AI 生成的策略在一张列表里，一个信封、四种引擎。每张卡标明哪些数字是“回测”、哪些是“上线以来”；内置策略只读，可“复制并修改”、可隐藏。打开一条策略进入它的编辑页（规则白话、公式、回测、对比、体检、上线记录）：
  - **大盘择时（温度计）**：三种持仓规则（估值档、估值底仓 + 温度计加减仓、温度计信号），样本内外对比、交易成本与滑点敏感度；可“设为首页在用”，确认框列出全部影响；
  - **条件择时**：20 种条件的单标的规则，支持 A 股 / ETF / 指数与**加密现货/永续**，内置分批建仓、冷却期、止盈/止损/移动止盈、参数扫描、Walk-Forward 与蒙特卡洛压力检验；
  - **轮动**：ETF / 宽基动量轮动；
  - **多因子**：多股截面组合回测，严格 T 日点时决策、T+1 复权收盘成交、中途退市清算、单行业持股上限与双边成本，支持从选股器一键带入。
- **一句话建策略与体检**：用一句话描述买卖条件，生成受限的规则 JSON（没配模型时用本地规则解析），回测并做 5 项防过拟合体检（交易次数、样本外、参数扰动、成本加倍、常识），每改一句留一个版本并排比较。
- **信号表现**：每类信号（仓位、择时、选股方案、资讯、个股事件、我的策略）回测和上线以来分两组列，各写各的结论；上线满 30 个到期样本才给结论。
- **高级工具**：参数网格和多策略母组合。
- **组合分析与优化**：定期/阈值再平衡（含双边成本与逐期守恒归因）、定投模拟、Ledoit-Wolf 收缩协方差优化（风险平价 / 最小方差 / 最大夏普）、压力情景测试与通达信三级回退 Brinson 行业归因。
- **A 股模拟盘与强制核心风控**（顶栏“持仓”：持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合）：一个账户可以跟踪多条策略，每条有资金上限和方式（只记录 / 提案审批 / 自动模拟，AI 生成或体检未通过的策略不能自动模拟）；按策略调仓只买卖它范围内、归它名下的持仓，预览里列出不会动的持仓。委托回放制撮合（T+1、整手、佣金印花税、滑点、除权、涨跌停），内置**全局一键熔断**、单日买入上限、单标的持仓占比上限、单日笔数上限、黑白名单与禁买 ST 规则，全链路记录审计日志。

### 4. 实时新闻、事件日历与复合告警
- **实时快讯与公告**：内置 10+ 免费新闻与公告源（东财 7×24、新浪、华尔街见闻、同花顺、财联社电报、东财/巨潮公告、OKX 公告、CoinDesk/Cointelegraph RSS 等），支持跨源聚类去重、可解释重要度（0–3）打分、全站快讯抽屉与分级保留清理。
- **事件驱动日历**：自动同步业绩预告、限售解禁、股东增减持、股票回购与机构调研，并兼容自定义 CSV 导入。
- **复合条件告警与推送**：支持行情、收盘因子、重要新闻与加密永续指标的多条件组合告警，接入钉钉、飞书、企业微信、Telegram 与静默时段限频推送。

### 5. 加密多交易所与 Polymarket 预测市场
- **加密现货与永续分析（只读）**：支持 Binance（自动降级 Vision 公共镜像防 451）与 OKX 现货/永续 K 线、资金费率年化、持仓量（OI）、期现基差、多空账户比、实时强平流及「杠杆过热 / 冰点」共振信号与告警。
- **Polymarket 工具箱**：盘口与现货实时采集、Student-t 肥尾定价评估、时间聚类延迟回放（Taker/Maker）、二元与 NegRisk 套利监控、鲸鱼成交流及模拟盘分级执行（`shadow` → `hitl` → `auto_sim`）。

### 6. Web AI 投研副驾 & 标准 MCP 只读服务端
- **网页一站式配置（告别环境变量）**：在「系统设置 → AI」里填写任意 OpenAI 兼容接口的接口地址（通常以 /v1 结尾）、模型 id 和 API Key，不预置任何厂商；没配置模型时各处显示规则摘要，照常可用；API Key 独立持久化并全程脱敏（只进不出、换主机须重填、保存即热生效），支持连通性测试与每日配额限制。“思考档位”默认关闭：短任务（资讯打标、一句话建策略/选股、盘后简报、白话解读）固定关闭思考，只有副驾、调仓提案排雷、个股诊断、复盘医生、回测收益解释跟随设置；按接口地址识别常见服务商发对应的思考参数，服务商不接受时自动退一级并记住，另有“附加请求参数（JSON）”兜底。
- **统一 19 个只读本地投研工具**：多轮 Tool Calling + SSE 流式编排，外部文本统一隔离包裹防 Prompt Injection，绝不暴露下单或写配置权限（`query_screener` 可按价格、涨跌幅、成交额、换手率、市值、PE 区间与代码前缀、上市板块筛选，返回总数并可翻页）：
  - `get_market_overview` / `get_stock_profile` / `get_stock_news_and_events` / `get_stock_research_and_qa`
  - `query_screener` / `get_portfolio_and_sim` / `get_crypto_derivatives` / `get_macro_snapshot`
  - `run_custom_backtest_preview` / `run_multifactor_preview` / `search_research_notes`
  - `get_track_record` / `get_market_cloud_summary` / `get_unusual_moves` / `get_market_news` / `get_data_health`（v4：信号表现（回测与上线以来分开）、行业云图摘要、盘中异动、全市场重要资讯、数据健康）
  - `get_us_security` / `get_us_market_overview` / `get_crypto_market_overview`（v7：美股个股与美股大盘需装美股插件，加密市场读本地已同步数据；美股、加密页面的副驾以各自市场为大盘背景）
- **全站副驾与四大场景**：顶栏「问 AI」抽屉与全屏模式（左栏历史会话；旧地址 `#/research/ai` 自动打开全屏）（会话持久化、工具轨迹折叠、安全无 HTML 注入渲染、导出与一键存研究笔记）+ 顶栏上下文抽屉 + 四大业务场景一键入口（看盘**AI 深度体检**、模拟盘/组合**AI 复盘医生**、回测**AI 过拟合挑刺**、调仓提案**规则+AI 排雷检查**）。
- **标准 MCP Server（`mt mcp`）**：直接复用同一套 19 个只读工具，通过 stdio JSON-RPC 2.0 供 Claude Code、Antigravity、Cursor 等外部 AI 客户端接入。

### 7. 可选插件：美股与同花顺金融数据
- **外部插件与官方插件源**：插件是独立子进程，经 stdio JSON-RPC 2.0（协议 v1 / v2）只返回数据，不打开任何数据库文件。主程序内置[官方插件源](https://github.com/mistquay/market-thermometer-plugins)，索引带 minisign（Ed25519）签名、安装包逐个核对 SHA256；按版本目录安装，新版本先过健康检查才切换，可一键回滚，不会自动升级。默认不装任何插件，**没装时相关入口一个都不出现**。在「系统 → 插件」里安装。
- **美股行情（`us-market`）**：美股看盘（报价、分时、5 分钟、日 K）、自选、中英文搜索，首页“隔夜美股”卡（美股收盘后到 A 股开盘前，看主要指数、中概股和纳指 ETF 的收盘涨跌）；K 线读盘与风险地图按美股规则（1 股起买、没有涨跌停、美元）。数据来自 Yahoo、腾讯、东财等免费公开接口，**不是交易所授权数据**，插件持续三方比对、发现变慢就降级。五因子评分在美股上单独回测没有达标（[报告](docs/ux-review/2026-12-18-us-readbar.md)），页面**只作描述，不出买入信号**；美股不进选股、云图和模拟盘。
- **同花顺金融数据（`ths-finance`）**：要自己用同花顺账号申请 Key，填在插件设置里（不填时插件不发任何请求，同花顺模块整块隐藏）。填好后首页“今天哪些股票有情况”合并涨停、炸板、跌停与异动原因，看盘页显示个股近 30 天的异动原因；日线只作参考源做交叉核对与补缺，不覆盖主源。真 Key 下的权限、更新时间与限流还在核实中。

---

## 系统架构

```mermaid
flowchart TB
    Web["React 19 + Vite SPA<br/>(embed 进单一二进制 · 单连接 SSE 总线 /api/stream?mux=1)"]
    MCP["外部 AI 客户端<br/>(Claude Code / Antigravity / Cursor)"]

    subgraph Core["mt 单一 Go 二进制"]
        API["Web Server & Auth<br/>(Cookie 会话 / 限流 / 审计)"]
        AI["AI Agent & MCP Server<br/>(多轮 Tool Calling · 19 个只读工具)"]
        Engine["投研计算核心<br/>(温度计 / 选股 / CYQ / 策略回测与体检 / 组合 / 核心风控)"]
        Jobs["调度与实时总线<br/>(LiveQuoteHub / NewsHub / AlertEngine / Sync)"]
        PluginHost["插件宿主<br/>(内置 Go 源 + stdio JSON-RPC 2.0 外部插件：美股、同花顺等)"]
    end

    subgraph Storage["三库冷热分层（零 CGO 模式分析库回退纯 Go SQLite）"]
        Meta["data/mt.db (SQLite WAL)<br/>配置 / 策略 / 模拟盘 / 新闻 / 板块 / 笔记 / AI 会话"]
        Duck["data/market.duckdb (DuckDB)<br/>全市场日线 / 估值 / 财报分红 / 加密 K 线 / 因子截面"]
        Tick["data/tick.duckdb (DuckDB)<br/>Polymarket 高频盘口与现货快照"]
    end

    Web <-->|"REST + 单条复用 SSE"| API
    MCP <-->|"stdio JSON-RPC (mt mcp)"| AI
    API --> Engine
    API --> AI
    API --> Jobs
    AI --> Engine
    Jobs --> PluginHost
    Engine --> Storage
    Jobs --> Storage
```

---

## 快速开始

### 环境要求
- **Go 1.27+**（与 `go.mod` 一致；启用 DuckDB 分析引擎时需本机 C 编译器并设置 `CGO_ENABLED=1`；无 C 环境可设 `CGO_ENABLED=0` 回退纯 Go SQLite 模式，能力差异见下表）
- **Node.js 20+** 与 **pnpm**（仓库只提供 `pnpm-lock.yaml`，用于构建前端静态资源）

### 分析引擎与发布产物

| 产物 | 构建方式 | 分析引擎 |
|---|---|---|
| GitHub Release 二进制（Linux / Windows / macOS） | `CGO_ENABLED=0` | SQLite 回退（`sqlite-fallback`） |
| GHCR Docker 镜像 `:latest` / `:vX.Y.Z` / `:nightly`（`docker-compose.yml`） | `CGO_ENABLED=0` | SQLite 回退（`sqlite-fallback`） |
| GHCR Docker 镜像 `:main` / `:sha-<7位>`（`Dockerfile.duckdb`，测试机自动部署用，见 [deploy/README-deploy.md](deploy/README-deploy.md)） | `CGO_ENABLED=1`，arm64 / amd64 原生构建 | DuckDB |
| 本机源码构建，`CGO_ENABLED=1` | 需 C 编译器 | DuckDB |

启动日志里的“分析引擎: …”会显示当前实际使用的引擎。两种引擎的差异：

- **SQL 兼容性**：部分分析 SQL 目前只在 DuckDB 下可用，SQLite 回退模式下首页市场广度、因子研究、多因子截面回测与调仓提案、通达信盘后包同步、现金分红写入、Polymarket 评估覆盖率等功能会报错或不可用（正在修复）。需要完整功能时请用 `CGO_ENABLED=1` 从源码构建。
- **并发与性能**：SQLite 回退模式下分析库只有 1 个连接，读请求要排在写请求后面；DuckDB 模式为 4 个连接的列式引擎，大范围回测与截面查询更快。
- **Parquet 快照导出**：仅 DuckDB 模式支持。
- **数据文件不通用**：两种模式都使用 `market.duckdb` / `tick.duckdb` 文件名，但回退模式写出的实际是 SQLite 文件，与 DuckDB 文件互不兼容，切换模式前先备份，不要直接复用同一个数据目录。
- **进程并存**：DuckDB 模式下文件有独占写锁，`mt mcp` 不能与运行中的 `mt serve` 同时打开同一数据目录（见下文 MCP 提示）。

### 1. 从源码构建与启动

```bash
# 1. 构建前端产物（输出至 internal/webui/dist，由 Go embed 打入二进制）
cd web
pnpm install
pnpm build
cd ..

# 2. 编译单一可执行文件（推荐开启 CGO 以启用 DuckDB 冷热分层）
# Linux / macOS:
CGO_ENABLED=1 go build -trimpath -o mt ./cmd/mt
# Windows PowerShell:
# $env:CGO_ENABLED="1"; go build -trimpath -o mt.exe ./cmd/mt

# 3. 零配置启动（无需手工准备 config.yaml）
./mt serve
```

启动后浏览器访问 `http://127.0.0.1:8080`：
1. 首次打开会引导设置管理员口令（bcrypt 哈希保存在 `data/mt.db`）；
2. 进入首页即可一键同步核心市场数据，或在「数据同步」页同步全市场行情、通达信板块、事件日历与交易日历；
3. 进入 **系统设置 → AI 投研配置** 选择模型预设并填入 API Key，点「测试连接」并保存即可启用全站 AI 副驾。

### 2. Docker 运行

```bash
docker compose up -d
```

默认只在宿主机 `127.0.0.1:8080` 上提供服务，数据持久化至 `./data`；镜像为 `CGO_ENABLED=0` 构建，使用 SQLite 回退引擎（见上文能力差异）。**首次初始化管理员口令前，不要把端口暴露到公网**。如需远程访问，请走 Tailscale 等内网通道，或用反代域名访问并设置 `MT_ALLOWED_HOSTS`、启用 `-trust-proxy`（详见 [部署指南](docs/deploy.md)，经 Cloudflare Tunnel 暴露见其第 2.1 节）。

### 3. 常用命令行速查

```bash
mt serve [-db data/mt.db] [-listen 127.0.0.1:8080] [-schedule=true] [-news=auto]
mt sync [-db data/mt.db]                 # 一次性同步核心指标与行情
mt calendar sync [-db data/mt.db]        # 同步深交所官方交易日历
mt tdx boards-sync [-db data/mt.db]      # 同步通达信行业/概念板块
mt tdx pack-sync [-db data/mt.db]        # 拉取通达信官网盘后全市场日线包
mt valuation [-db data/mt.db] [-full]    # 补齐个股估值（通达信股本与专业财务数据 × 本地日线，见 docs/valuation.md）
mt news fetch [-db data/mt.db]           # 执行一轮实时快讯抓取
mt crypto perp-sync [-db data/mt.db]     # 同步加密永续 K 线 / 资金费率 / OI / 多空比
mt mcp [-db data/mt.db]                  # 以标准 stdio MCP Server 模式运行只读投研工具
mt mcp -remote https://host/api/mcp -token-file <path>  # 远程只读 MCP：stdio 转发到服务器，不打开本地数据库
mt doctor [-db data/mt.db] [-json] [-offline]  # 只读诊断：三库文件与引擎格式、代理设置、各免费上游一次轻量探测；全部健康退出码 0
mt probe realtime [-focus 600519] [-out report.json]  # 只读实测（交易时段手动运行）：通达信与腾讯批量报价、分时、逐笔、排序行情、MAC 异动与板块的耗时与字段，不打开数据库
```

### 4. 接入外部 AI 客户端（MCP）

在 Claude Code、Antigravity 或 Cursor 的 MCP 配置中加入：

```json
{
  "mcpServers": {
    "market-thermometer": {
      "command": "/path/to/mt",
      "args": ["mcp", "-db", "/path/to/data/mt.db"]
    }
  }
}
```

> **提示**：由于 DuckDB 文件锁限制，在 `CGO_ENABLED=1` 模式下，`mt mcp` 暂不支持与正在运行的 `mt serve` 同时打开同一个数据库目录；建议停止 `mt serve` 后调用或指向只读副本（设置页「AI 投研配置 → MCP 外部客户端接入」也提供一键复制配置）。

**远程模式**：数据在服务器上、AI 客户端在另一台电脑上时，在服务器设置页签发只读 Bearer 令牌（需再输口令，只显示一次，可吊销），然后在客户端电脑运行 `mt mcp -remote https://<服务器>/api/mcp -token-file <令牌文件>`。远程模式不打开任何本地数据库，也就没有上面的文件锁问题。注意 `get_portfolio_and_sim` 与 `search_research_notes` 会返回持仓、模拟盘和研究笔记等私人数据。详见 [docs/mcp-remote.md](docs/mcp-remote.md)。

---

## 开发与测试

本地只做编译检查，完整测试由 CI（`.github/workflows/ci.yml`）在 PR 上执行，协作规则见 [AGENTS.md](AGENTS.md)。

```bash
# 本地门禁：格式、编译与静态检查
gofmt -l ./cmd ./internal
go build ./...
go vet ./...
pnpm --dir web typecheck

# 完整门禁（CI 执行，也可在本地按需手动运行）
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=1 go test -race -count=1 ./...
pnpm --dir web test
pnpm --dir web lint
pnpm --dir web build
```

---

## 文档索引

- [代码结构](docs/architecture.md) — 分层、大包里的文件分组、依赖边界、新代码该放哪里
- [架构与温度计模型设计](docs/design.md) — 估值层 ERP、四维择时模型与历史回测基线
- [部署与运维指南](docs/deploy.md) — Docker Compose（推荐）、Caddy HTTPS 反代、备份与二进制 + systemd 备选方式；第 9 节是插件的安装、升级、回滚、签名与排障
- [A 股模拟盘口径说明](docs/sim.md) — 撮合规则、除权折算、成本与核心风控
- [个股估值口径](docs/valuation.md) — 总市值、PE(TTM)、PB、股息率的免费数据来源、点时口径与实测误差
- [A 股盘中行情引擎](docs/quote-engine.md) — 通达信主腾讯备、焦点 1.5 秒、分时与当前 K 服务端合成、逐笔增量、SSE 主题与节流、配置与实测
- [外部插件协议规范](docs/plugin-protocol.md) — stdio JSON-RPC 2.0 插件协议 v1 / v2：握手、错误码、`health.check`、`market_source` 与 `dataset_source`；方法与字段以 [JSON Schema](docs/plugin-protocol/schema/README.md) 为准。官方插件、Go SDK 与插件模板在 [market-thermometer-plugins](https://github.com/mistquay/market-thermometer-plugins)
- [外部数据导入格式](docs/import.md) — 自定义 CSV 日线与事件导入说明
- [Polymarket 模块文档](docs/polymarket.md) — 盘口采集、公允定价、评估回放与套利监控
- [交易时段实时链路实测](docs/realtime-probe.md) — 行情源耗时、批量上限、快照新鲜度与 SSE 推送延迟，行情引擎选源与定频的依据
- [平台演进路线图](docs/roadmap.md) — 核心与插件边界、交易安全红线与各阶段演进记录
- [产品体验评审](docs/ux-review/README.md) — 评审人设、评分维度、场景 S1–S25 与历次报告

---

## 开源致谢

- 公开 A 股数据源接口规范（通达信盘后包、深交所官方日历、财联社电报本地签名、巨潮公告、事件驱动日历、研报/互动问答/龙虎榜/宏观利率以及本地筹码分布 CYQ 算法）参考自 [simonlin1212/a-stock-data](https://github.com/simonlin1212/a-stock-data)（Apache-2.0 License），特此致谢。
- 感谢 [bensema/gotdx](https://github.com/bensema/gotdx)、[duckdb/duckdb-go](https://github.com/duckdb/duckdb-go)、[modernc.org/sqlite](https://gitlab.com/cznic/sqlite)、[Apache ECharts](https://echarts.apache.org/) 与 [Lightweight Charts](https://github.com/tradingview/lightweight-charts) 等优秀开源项目。

## 免责声明

本项目仅用于个人量化投研、数据可视化与技术学习，**不构成任何投资建议**。系统默认仅提供只读分析与模拟盘验证，不包含实盘自动下单能力；任何基于本项目数据或模型做出的投资决策，风险由使用者自行承担。
