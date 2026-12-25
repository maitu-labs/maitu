# 外部进程插件协议（v1 / v2）与插件源规范

> 2026-12-21 更新（v8：`market_source` 新增 4 个能力）。外部插件是独立的子进程，通过**标准输入输出上按行分隔的 JSON-RPC 2.0** 与宿主通信。
> 协议有两个版本：**v1**（现有插件，清单不写 `protocolVersion`）和 **v2**（清单写 `protocolVersion: 2`）。v1 插件不用改一行就能继续用；v2 能力全部是“声明了才调用”。
> **方法、参数与返回值以 JSON Schema 为准**：[`plugin-protocol/schema/`](plugin-protocol/schema/README.md)。主仓库测试会把 Schema 的示例解码进宿主的 Go 结构体（不允许未知字段），插件仓库 CI 比对两边 Schema 的哈希；本文只写 Schema 表达不了的约定（握手、错误码怎么处理、宿主怎么调用、口径）。
> 安装、升级、回滚、签名与排障见 [deploy.md 第 9 节](deploy.md#9-插件)。
>
> **许可**：本文可以按本仓库的 AGPL-3.0 使用，也可以按 [MIT](plugin-protocol/LICENSE-MIT) 使用，任选其一。照着它写插件，不会因此受 AGPL-3.0 约束。

## 0. 现状与运行环境

- 官方插件在 [`maitu-labs/maitu-plugins`](https://github.com/maitu-labs/maitu-plugins)：Go SDK（`sdk/go/mtplugin`，处理握手、错误码、`health.check`、限速）、与本仓库逐字节一致的 Schema（`sdk/schema/`）、新插件模板，以及官方插件 `us-market`（美股行情，`market_source`）、`ths-finance`（同花顺金融数据，`dataset_source` + `stock_source`，要自己申请 Key）、`hello`（联调示例）。写新插件请从那里的模板开始。
- 官方插件源 `https://maitu-labs.github.io/maitu-plugins/registry.json` 内置在主程序里，索引带 minisign 签名（见 §1）。默认不装任何插件。
- 本仓库只带单文件 Python SDK `examples/plugins/sdk/mtplugin.py` 和几个 v1 示例（见 §9），用于本机开发。
- 官方镜像是 distroless（没有 shell、Python、Go）：镜像里**只能运行静态编译的二进制插件**（`CGO_ENABLED=0`）。`runtime: python` 只适合本机运行，官方源不收 Python 插件。
- 插件只返回数据，入库一律由宿主做。插件**不得**打开 `data/mt.db`、`data/market.duckdb`、`data/tick.duckdb`；自己的缓存只能放在 `data/plugin-cache/<插件名>/`。
- 内置优先：与内置插件同名（任一角色）的外部插件不能安装，已安装的也不挂载。

## 1. 插件源 `registry.json`

插件源在 Web「系统 → 插件 → 插件源管理」里添加（HTTPS 的 `…/registry.json` 或 Git 仓库），本机目录用 CLI 登记：`mt plugin add-source [-name 名称] <目录>`。官方插件源内置、不可删除。

- **格式**：官方源用 schema 2，完整定义见插件仓库的 [`sdk/schema/registry.schema.json`](https://github.com/maitu-labs/maitu-plugins/blob/main/sdk/schema/registry.schema.json)。每个插件有 `versions`（从新到旧，官方源最多保留 5 个，每个版本带 `protocolVersion`、`minHostVersion` 和各平台的 `url` + `sha256`），同时平铺最新版本的 `version`、`downloads`；索引带递增的 `serial`。主程序也认只有平铺 `version` + `downloads` 的 schema 1（视为只有一个版本），不认识更高的 schema 时拒绝并提示升级主程序。

  ```json
  {
    "schema": 2, "id": "official", "name": "脉图官方插件源", "serial": 6, "updatedAt": "2026-12-17T21:32:55Z",
    "plugins": [{
      "id": "market_source/us-market", "name": "us-market", "kind": "market_source", "label": "美股行情",
      "runtime": "binary", "protocolVersion": 2,
      "versions": [
        {"version": "0.1.1", "protocolVersion": 2, "minHostVersion": "0.1.0", "releasedAt": "…",
         "downloads": {"linux/arm64": {"url": "https://github.com/…/us-market_0.1.1_linux_arm64.zip", "sha256": "…"}}},
        {"version": "0.1.0", "…": "…"}
      ],
      "version": "0.1.1", "downloads": {"…": "…"}
    }]
  }
  ```

- **签名**：索引旁边放 `registry.json.minisig`（minisign，Ed25519）。官方源用主程序内置的公钥验签；第三方源添加时可以填公钥，填了就固定下来按同样规则验签，不填的是“未签名源”，安装时要二次确认。验签失败或 `serial` 比上次见过的小时拒绝新索引、保留上一次的。签名、换钥与排障见 [deploy.md 9.1、9.4](deploy.md#91-官方插件源)。
- **安装包**：远程插件源必须为当前平台提供 HTTPS 安装包（zip：二进制 `plugin` / `plugin.exe` + `plugin.json`）和 `sha256`。宿主校验哈希、核对包内 `plugin.json` 的 ID、类型、版本与索引一致、检查协议版本与 `minHostVersion`（见 §4.2）、Linux 下检查是静态链接的 ELF，再用临时进程做一次 `health.check`，通过才挂载。安装目录按版本存放：`data/plugins/<类型>__<名称>/<版本>/`，可回滚到上一个版本（见 deploy.md 9.2）。
- 只有 CLI 登记的本地插件源可以不带安装包：`runtime: "binary"` 直接复制目录里的 `plugin` 可执行文件，`runtime: "go"` 现场 `CGO_ENABLED=0 go build`，`runtime: "python"` 用 `python -I main.py` 启动。本地源没有签名，按“未签名源”处理。

## 2. 清单 `plugin.json`

完整字段见 [`manifest.schema.json`](plugin-protocol/schema/manifest.schema.json)。

```json
{
  "name": "us-market", "kind": "market_source", "version": "0.1.0", "label": "美股行情",
  "protocolVersion": 2, "minHostVersion": "1.9.0",
  "provides": ["market_source"], "markets": ["US"], "maxBatch": 50,
  "runtime": "binary",
  "capabilities": ["meta", "calendar", "securities", "search", "quotes", "bars.daily", "bars.intraday", "actions", "fundamentals"],
  "config": [{"key": "api_key", "label": "API Key（可选）", "secret": true}]
}
```

| 字段 | 版本 | 说明 |
|---|---|---|
| `name` | v1 | 1–40 个小写字母、数字、`-`、`_` |
| `kind` | v1 | 主类型；插件 ID 为 `kind/name` |
| `version`、`label`、`author`、`category`、`icon`、`tags`、`description` | v1 | 展示用 |
| `uiModule` | v1 | 如 `crypto`、`predict`：启用后点亮侧栏对应模块 |
| `runtime`、`entry` | v1 | `binary` / `go` / `python`；`entry` 为脚本入口 |
| `metrics` | v1 | `metric_source` 提供的指标 |
| `capabilities` | v1 | 能力名。v2 插件只有声明了的能力才会被调用（可在 `initialize` 回包里改写） |
| `config` | v1 | 配置字段；`secret: true` 的值在页面、日志、错误信息里打码；`required: true` 的项为空时插件页显示“待填写设置”，启用时也会校验 |
| `env` | v1 | 允许从宿主继承的环境变量名，不能以 `MT_` 开头 |
| `protocolVersion` | **v2** | 缺省 1。写 2 时宿主发 v2 握手 |
| `minHostVersion` | **v2** | 最低主程序版本（语义化版本，可带 `v`）。缺省不限 |
| `provides` | **v2** | 同一进程挂载的全部角色，**必须包含 `kind`**；缺省只有 `kind` |
| `markets` | **v2** | 覆盖的市场（2–8 位大写字母，如 `US`、`HK`、`CN`）；`market_source` 必填 |
| `maxBatch` | **v2** | `quotes.snapshot` / `fundamentals.snapshot` / `events.upcoming` / `estimates.snapshot` 单次最多代码数，缺省 50，上限 1000 |
| `maxConcurrency` | **v2** | 一个进程能同时处理几个请求，缺省 1（一次一个），上限 16，见第 3 节 |

`market_source`、`dataset_source` 两个类型，以及 `provides`、`markets`，都要求 `protocolVersion: 2`。

## 3. 传输与进程模型

- 每行一条完整 JSON；单条消息上限 32 MB。**stdout 只能输出协议消息**，日志写 stderr（宿主保留最近 50 行在插件页显示）。
- 懒启动：第一次调用时启动进程并发送 `initialize`。改配置、停用或卸载时宿主发 `shutdown` 后结束进程（连同子孙进程）。
- 每个进程同一时间只处理一个请求，除非清单声明了 `maxConcurrency`（见下）。`stock_source`、`crypto_source` 默认最多 2 个并发进程，其他类型 1 个；每个进程各自收到 `initialize`。
- 单次调用默认超时 60 秒，超时即结束进程，下次调用重启；10 分钟内最多启动 5 次，超过后暂停调用。调用方主动取消导致的重启不计数。
- **并发处理（可选，v2）。** 清单写 `"maxConcurrency": N`（N > 1）后，宿主在同一个进程里最多同时发 N 个请求，不等上一个响应；插件要能并行处理，响应可以乱序，按 `id` 对应，每条响应整行写出、不能交错。`initialize` 总是单独发，答完才有后续请求。
  - 只有一个进程，所以插件里的限速和缓存仍是一份，并发不会增加对上游的请求频率。
  - 调用方取消或到期时只丢弃那一个响应，不结束进程；插件照常答完，答完前占一个名额。超时 60 秒、退出或输出对不上号时照旧结束进程，正在进行的请求一起失败。
  - 名额占满时，这一次 `health.check` 跳过，不算失败。配置里把这个插件的 `pool_size` 设成大于 1 时，`maxConcurrency` 不生效，宿主会记一行日志。
  - 不认识这个字段的旧版主程序照旧一次发一个；没写这个字段的插件在新版主程序里也照旧。Go SDK 按清单自动并行分发。
- 返回的数据一律按不可信输入校验（数值有限、日期格式、条数上限、字段截断）。

## 4. 版本协商

### 4.1 `initialize`

| 清单 | 宿主发送 | 插件回包 |
|---|---|---|
| 不写 `protocolVersion`（v1） | `{"protocol": 1, "config": {...}}`（与以前逐字节一致） | 任意，宿主不解析（惯例回 `{}`） |
| `protocolVersion: 2` | `{"protocol": 2, "hostVersion": "1.9.0", "config": {...}}` | `{"protocolVersion": 2, "capabilities": [...], "markets": [...]}` |

- v2 插件回 `{}`、`null` 或 `protocolVersion: 1` 的，宿主按 v1 处理（不调用 `health.check`，不做 §5 的错误码处理），并在插件日志里记一行。回报宿主不认识的版本（如 3）视为初始化失败。
- `capabilities` 省略时沿用清单；`markets` 只能是清单 `markets` 的子集，多出来的忽略并记日志。
- `config` 中以 `_` 开头的键由宿主注入（如 `_http_proxy`），插件可按需使用。
- 协商结果在插件接口返回的进程状态 `process` 里（`protocol`、`capabilities`、`markets`，以及 §5、§6 的 `notConfigured`、`unauthorized`、`cooldownUntil`、`cooldownReason`、`health`）。插件页据此提示：插件报告未配置（`-32001` 或 `health.check` 自报 `not_configured`）、必填项为空，或安装时的健康检查报告未配置时，卡片状态写“待填写设置”并附插件给的说明和“去填写”按钮；数据健康页按插件显示一行。改配置后宿主清掉协商结果，下次调用重新握手。重启或改配置之后插件还没跑过、也没有通过安装时的健康检查时，卡片状态写“未检查”（中性色），不写“已就绪”。

### 4.2 `minHostVersion`

- 发布版主程序的版本号是语义化版本（`v1.9.0`、`v1.9.0-rc.1`），按语义化版本比较（预发布版低于同号正式版）。
- 从 main 构建的开发版（`dev`、`main-<sha>`、`nightly-<日期>-<sha>`、`sha-<sha>`）视为最新版，满足任何 `minHostVersion`。
- 主程序版本低于 `minHostVersion` 时：插件市场拒绝安装并给出白话原因（“插件 x 需要主程序 1.9.0 或更高版本（当前 1.8.2），请先升级主程序”）；已安装的不挂载，数据健康页“其他”分组下显示同样的原因。

## 5. 错误码（v2）

插件用 JSON-RPC `error` 返回业务错误，`error.data` 可带 `retryAfterSec`、`upstream`、`capability`（见 [`rpc.schema.json`](plugin-protocol/schema/rpc.schema.json)）。以下处理**只对协商为 v2 的插件**生效；v1 插件返回这些码时仍按普通业务错误处理，错误文字与以前一致。

| 码 | 含义 | 宿主怎么做 |
|---|---|---|
| `-32601` | 方法不存在 | 记住该方法缺失，之后不再调用（重启或改配置后重置） |
| `-32001` | 未配置（例如没填 Key） | 之后除 `health.check` 外的调用直接返回同样的错误；数据健康页**不显示这个插件的行**（填 Key 的入口在插件页），也不计入问题、不显示 0；改配置后重新尝试 |
| `-32002` | 无权限（如同花顺 2004） | 按调用范围记录（普通方法按方法名，`dataset.fetch` 按数据集），24 小时内同范围直接返回错误；数据健康页列出“未获授权：xxx”（取 `data.capability`，没有则用范围名） |
| `-32029` | 限流 | 按 `data.retryAfterSec` 冷却（缺省 60 秒，最长 1 小时），期间调用直接返回错误，调用方据此走备用源。`market_source` 的 4 个 v8 新方法只冷却该方法（见 §8.3） |
| `-32003` | 上游不可用 | 同一次调用内按 1、3、10 秒退避重试（`broker.place` 不重试）；连续 5 次失败后冷却 10 分钟。`market_source` 的 4 个 v8 新方法例外：不重试、只冷却该方法（见 §8.3） |
| `-32004` | 不支持该操作（沿用 v1） | 视为“该来源不提供”，调用方换用其他来源 |

- 冷却期内宿主直接返回的错误与插件返回的错误码相同，Go 代码可用 `errors.Is(err, ext.ErrRateLimited)` 等判断，或用 `ext.ErrorCode(err)` 取码。
- `health.check` 与 `shutdown` 不受冷却影响。
- `dataset.fetch` 对不支持的数据集请返回 `-32004`，不要返回 `-32601`（后者会让宿主认为整个 `dataset.fetch` 方法缺失）。
- 其他码（如 `-32000`、`-32602`）按普通业务错误处理，不会导致重启。
- 插件写的说明文字（错误、日志、健康说明）在返回给页面前会抹掉 `secret: true` 配置项的值。

## 6. `health.check`（v2，所有 v2 插件都要实现）

参数 `{}`，返回（见 [`lifecycle.schema.json`](plugin-protocol/schema/lifecycle.schema.json)）：

```json
{"status": "ok", "message": "白话说明", "unauthorized": ["cn.auction_snapshot"],
 "upstreams": [{"host": "query1.finance.yahoo.com", "requests": 120, "failures": 2, "forbidden": 0, "rateLimited": 0,
                "lastStatus": 200, "lastMs": 180, "lastAt": "2026-12-17T14:40:00Z", "cooldownUntil": null}]}
```

- `status`：`ok` | `degraded` | `down` | `not_configured`。
- 宿主每 60 秒检查一次**正在运行**、已启用的 v2 插件，不会为了检查去启动闲置插件；打开数据健康页时在后台补查一次（15 秒内只查一次），页面读的是最近一次结果。
- 不要在 `health.check` 里发外部请求，只报告插件内已有的统计。`upstreams` 的计数是进程启动以来的累计值，宿主自己算增量并入数据健康统计，主机名记为 `plugin:<插件名>/<host>`（主机名只保留字母、数字和 `.-_:[]`）。最多 50 个上游、200 个未授权项。
- 数据健康页“其他”分组下每个**已配置**的 v2 插件一行（清单里 `required` 的配置项还空着，或插件报了 `not_configured` / `-32001` 时不显示）：`ok` → 正常，`degraded` → 不完整，`down` → 缺失，`not_configured` → 不显示这一行，冷却中 → 不完整并显示到期时间，检查失败 → 不完整并附错误。

## 7. 一个插件多种角色（`provides`）

- 宿主用同一个进程把插件挂到 `provides` 列出的每个注册表。例如同花顺插件 `kind: "dataset_source"`、`provides: ["dataset_source", "stock_source"]`：一份 Key、一个进程，同时提供数据集和 A 股日线交叉校验。
- 每个角色都做内置重名检查；任一角色校验不过则整个插件不挂载。升级时去掉的角色、卸载时的全部角色都会注销。
- 按角色查找插件时可以用任一角色 ID（如 `stock_source/ths-finance`）。插件中心只显示一张卡片（主类型）。
- 只有主类型会自动进入该类的主链路（例如自动追加到个股日线源列表）；`provides` 里的其他角色要按名字引用，不会被自动排进去。同花顺的 `stock_source` 角色只做交叉校验，就靠这一条。

## 8. 方法

方法名、参数与返回值以 Schema 为准：每个方法在对应文件的 `$defs` 里有 `<方法名>.params` / `<方法名>.result`，并带示例。下面只列方法在哪个文件里、宿主什么时候调用，以及 Schema 表达不了的口径。

### 8.1 通用（所有插件）

| 方法 | 版本 | Schema |
|---|---|---|
| `initialize` | v1/v2 | [`lifecycle.schema.json`](plugin-protocol/schema/lifecycle.schema.json)（`initializeParams` / `initializeResult`），协商规则见 §4.1 |
| `shutdown` | v1/v2 | [`lifecycle.schema.json`](plugin-protocol/schema/lifecycle.schema.json) |
| `health.check` | v2 | [`lifecycle.schema.json`](plugin-protocol/schema/lifecycle.schema.json)，宿主怎么用见 §6 |
| 请求、响应、错误码 | v1/v2 | [`rpc.schema.json`](plugin-protocol/schema/rpc.schema.json)，处理见 §5 |
| 清单 `plugin.json` | v1/v2 | [`manifest.schema.json`](plugin-protocol/schema/manifest.schema.json)，见 §2 |

### 8.2 v1 类型

v1 类型（除 `news_source` 外）没有 Schema，字段以宿主代码 `internal/plugin/ext/adapters.go`、`broker.go` 为准；下表只是索引，新插件请优先用 v2 类型。

| 类型 | 方法 | 参数 | 返回 |
|---|---|---|---|
| `metric_source` | `metric.fetch` | `{metric, from, to}`（日期 `YYYY-MM-DD`） | `{points: [{date, value}]}` |
| `metric_source`（csindex） | `radar.perf`（可选） | `{code, from, to}`（`to` 已加 1 天） | `{rows: [{date, close, pe, peg, tradingValue}]}` |
| `stock_source` | `stocks.list` | `{}` | `{stocks: [{code, kind, delisted}], names?: {"600000": "浦发银行"}}`；不提供时返回 `-32004` |
| `stock_source` | `stocks.bars` | `{code, from, to}` | `{bars: [{date, close, mult}], ext?: [{date, open, high, low, volume, amount, peTtm, pb, totalMv, floatMv}], name?}` |
| `stock_source` | `stocks.barsBatch`（可选，清单声明 `barsBatch`） | `{requests: [{code, from}], to}` | `{items: {"600000": {bars, ext?, name?}, "000001": {error}}}` |
| `fund_source` | `funds.list` | `{}` | `{funds: [{code, name, type}]}` |
| `fund_source` | `funds.nav` | `{code, from}` | `{navs: [{date, nav, accNav}]}` |
| `crypto_source` | `crypto.klines` | `{symbol, interval, from, to}`（Unix 毫秒） | `{klines: [{t, o, h, l, c, v, q}]}` |
| `crypto_source` | `crypto.price` | `{symbol}` | `{price}` |
| `prediction_source` | `pm.events` | `{query}` | `{events: [...]}` |
| `prediction_source` | `pm.eventsAfter` | `{query, cursor}` | `{events: [...], nextCursor}` |
| `prediction_source` | `pm.search` | `{text, limit}` | `{events: [...]}` |
| `prediction_source` | `pm.priceHistory` | `{token, from, to, fidelity}` | `{points: [{t, p}]}` |
| `prediction_source` | `pm.book` | `{token}` | `{book: {token, time, bids, asks}}` |
| `prediction_source` | `pm.books` | `{tokens}` | `{books: [...]}` |
| `prediction_source` | `pm.topActive` | `{limit}` | `{events: [...]}` |
| `prediction_source` | `pm.recentTrades` | `{user, condId, limit}` | `{trades: [...]}` |
| `news_source` | `news.fetch` | 见 [`news_source.schema.json`](plugin-protocol/schema/news_source.schema.json) | 同左 |
| `notifier` | `notify.send` | `{config, proxy, title, lines, markdown, text}` | `{}` |
| `broker` | `broker.account` / `broker.place` / `broker.cancel` / `broker.orders` | 见 `internal/plugin/ext/broker.go` | 资金持仓、订单 |
| `strategy` | `strategy.run` | `{bars: [{date, close, high, low, volume}], settings: {window: 20}}` | `{positions: [{date, weight, reason}]}` |

说明：

- 宿主目前不调用 `stocks.ext`、`stocks.names`：扩展行情与名称请放在 `stocks.bars` / `stocks.barsBatch` 的 `ext`、`name` 字段，或 `stocks.list` 的 `names` 里。`baostock_source` 示例里的 `stocks.ext`、`baostock.basic` 是示例自带的扩展方法。
- `stocks.barsBatch`：TDX 单批上限 50 只、查询区间最多回看 90 个自然日，宿主的全市场增量同步按 30–40 只分批。空 `bars` 表示请求成功但暂无数据；省略代码或返回 `error` 由宿主逐只重试。返回 `-32601` 时宿主记住能力缺失，之后直接走单标的接口。
- 个股插件在 `ext` 中提供 `peTtm`、`pb` 时应在 `capabilities` 中声明 `valuation`，「回填 K 线与估值指标」只选择声明了该能力的数据源。
- 外部策略须按输入顺序为每个交易日返回一条目标仓位，`weight` 在 0–1 之间；第 `t` 日的仓位只能引用截至该日的行情。
- 外部新闻（`news_source`）是不可信内容：`source` 一律改写为插件名，`id` 加上插件名前缀，标题和正文去掉控制字符后截断（300 / 5000 字），`url` 只放行 http/https，`importance` 夹在 0–5，秒级 `ts` 按秒换算，单次最多 500 条。已安装并启用的新闻插件会自动加入轮询（写进 `news.sources` 时按配置顺序），在插件页停用即不再轮询；与内置源同名时内置优先。
- 交易通道与实盘下单受交易安全红线约束：所有下单必须经核心风控，未经主人明确授权不得开启实盘自动下单。

### 8.3 `market_source`（v2：美股、港股等非 A 股市场）

不复用 `stock_source`：`stock_source` 的语义是“6 位代码 + 收盘价 + 除权乘数 + 进 A 股全市场同步”，海外代码混进去会污染选股、广度与因子快照。方法与能力名（清单 `capabilities` 里声明了才调用）：

| 方法 | 能力名 | 宿主什么时候调用 |
|---|---|---|
| `market.meta` | `meta` | 同步日历时读一次：记下数据授权说明，并与宿主内置的市场规则逐项核对（以宿主为准，只记差异） |
| `market.calendar` | `calendar` | 同步交易日历（含临时休市、提前收盘）；看盘页“今天与规则”、隔夜美股卡的显示时段都用它 |
| `securities.list` | `securities` | 同步标的清单到本地（分页），搜索先查本地 |
| `securities.search` | `search` | 本地清单搜不够时补查（看盘页与 ⌘K 搜索） |
| `quotes.snapshot` | `quotes` | 行情引擎按 `pollHintSec` 轮询自选与看盘页的报价，经实时推流送到页面 |
| `bars.daily` | `bars.daily` | 日 K、读盘与回测用的日线：宿主取不复权日线，美东 17:00 之后才把当天这根定稿入库 |
| `bars.intraday` | `bars.intraday` | 看盘页分时与 5 分钟 K，按需请求、不入库 |
| `corporate.actions` | `actions` | 跟日线一起取，拆股记成除权乘数，读盘与回测按拆股前复权 |
| `fundamentals.snapshot` | `fundamentals` | 宿主暂不调用（预留给美股估值） |
| `events.upcoming` | `events` | v8 新增。批量查近期财报日（交易所当地日期、是否预估、盘前 `bmo` / 盘后 `amc`）。宿主侧的调用方随 v8 后续包接入 |
| `estimates.snapshot` | `estimates` | v8 新增。批量查分析师一致预期（EPS、营收、评级分布、目标价；预期和目标价各自带币种）。调用方同上 |
| `news.list` | `news` | v8 新增。单只股票的资讯，上游原样交回，**插件不做相关性过滤**（过滤在宿主，可带上游标注的 `mentions`）。不进宿主资讯流、分级、推送和铃铛。调用方同上 |
| `financials.quarterly` | `financials` | v8 新增。单只股票的单季（`Q`）与全年（`FY`）财务，分不清的不返回。调用方同上 |

**只加能力，不升协议版本。** 给 `market_source` 加方法时只新增可选能力，已有方法的字段一个都不改，协议版本仍是 2，插件的 `minHostVersion` 不用抬。能力是“声明了才调用”，所以四种搭配都不出错：新主程序配老插件（没声明新能力）→ 宿主不调用，返回“不支持”，对应的块不出现；老主程序配新插件 → 老主程序不认识新能力名（协商只去空、去重、限长，不按名单过滤），不调用，其余照旧。契约测试见 `internal/plugin/ext/market_v8_test.go`。

参数与返回见 [`market_source.schema.json`](plugin-protocol/schema/market_source.schema.json)。`us-market` 的上游路由、延迟判断与代码换算见插件仓库的 [`plugins/us-market/README.md`](https://github.com/maitu-labs/maitu-plugins/blob/main/plugins/us-market/README.md)。

口径与校验：

- 代码用宿主统一写法（`AAPL`、类股用点号 `BRK.B`），由插件换算成各上游的写法；匹配 `^[A-Za-z0-9][A-Za-z0-9._^=-]{0,31}$`。
- `bars.daily` 的 `date` 是**交易所当地日期**，不要换算成北京日期；`bars.intraday` 的 `t`（该根 K 线开始时间）、报价的 `ts`（成交时间）、`asOf` 都是 Unix 毫秒（UTC）。`period` 为 `1m` / `5m` / `15m` / `30m` / `60m`；`adjust` 为 `none` / `forward` / `backward`。
- `market` 必须是协商后的市场之一；没声明能力的方法宿主不调用，直接当作“不支持”。
- 宿主校验：开高低收与报价价格为正的有限数，量额非负；日线和分钟 K 按时间排序、重复即整批拒绝、区间外的丢弃，高低价防御性夹紧；报价和估值的代码必须是请求过的且不重复；`pollHintSec` 夹在 3–300 秒；时区必须是 IANA 时区；字符串截断。条数上限：清单单页 20000、搜索 100、日线 20000、分钟 K 50000、日历 1200 天、公司行动 2000。
- `securities.list` 分页：`nextCursor` 为空表示最后一页；宿主最多翻 50 页，游标重复即停止。
- 实时报价先用轮询：宿主按 `pollHintSec` 调用 `quotes.snapshot`。推送式订阅要改进程模型，留到 v2.1。每条报价要如实给出 `delayed` 与 `delaySec`。

v8 新增四个方法的口径与校验：

- **先答缓存。** 没有声明 `maxConcurrency` 的插件同一时间只处理一个请求，慢请求会挡住 `quotes.snapshot`。四个新方法有没过期的缓存就立即返回，单次不超过 3 秒；`news.list`、`financials.quarterly` 没有缓存时现取，3 秒内取不到回 `-32003`。建议缓存时长：财报日和一致预期 12 小时，资讯 10 分钟，季度财务 7 天。
- **批量方法按代码说明状态。** `events.upcoming`、`estimates.snapshot` 的结果除 `items` 外还有 `none`（查过了、本来就没有，如 ETF、指数）、`pending`（还没取到，已排进插件后台队列）、`failed`（取失败，每条带 `reason` 和 `at`）。请求里的每个代码必须恰好落在这四者之一。宿主校验：返回没请求过的代码、同一代码出现在两处时整批拒绝；某个代码哪儿都没有，或它在 `items` 里的条目全部不合法被丢掉时，宿主把它记进 `failed`（只有部分条目不合法时只丢那几条，其余保留）——财报日是安全类信息，取不到不能悄悄变成“没有财报”。
- **时间和单位。** `events.upcoming` 的 `date` / `dateEnd` 是交易所当地日期（美股是美东日期）；`asOf`、`failed[].at` 是 RFC3339 UTC；`news.list` 的 `publishedAt` 是 Unix 毫秒（秒级的宿主按秒换算）。金额是金额本身（不是“亿”），按返回的币种：一致预期的 EPS 和营收按 `currency`，目标价按 `targetCurrency`（如 BABA 前者 CNY、后者 USD，宿主不猜）；季度财务按 `currency`。同比、ROE、毛利率按百分数（11.7 表示 11.7%），单季 ROE 不年化。`financials.quarterly` 的 `limit` 是 Q 与 FY 合计的行数，按报告期从新到旧。
- **不可信输入。** 数值必须有限，缺的字段是 `null` 不是 0；日期必须是 `YYYY-MM-DD`；`type` 只收 `earnings`、`timing` 只收 `bmo` / `amc` / 空串、`periodType` 只收 `Q` / `FY`，其余丢掉这一条；`estimated` 省略或为 `null` 表示不知道（宿主不当作“已确认”，页面按“日期待确认”处理），给了预估区间（`dateEnd`）的一律按预估处理；同一报告期、同一类型的财务出现两行时两行都丢（多半是单季和累计混了，不猜）；资讯标题去控制字符后截到 200 字，链接只放行 http/https，`mentions` 只留格式合法的代码；回来的代码必须是请求过的。条数上限：财报日每只 4 条，一致预期每只 1 条，资讯 30 条，季度财务 12 行。
- **错误码：新方法单独冷却、不重试。** `-32601` / `-32004` 当作“该来源不提供”，`-32001` 与 `-32002` 同 §5。`-32003`、`-32029` 和已有方法不同：只记在出错的那个方法上，**不连累 `quotes.snapshot` 等已有方法**。`-32003` 不做退避重试，直接返回给调用方（当作“暂未取到”，下次再取），同一方法连续 5 次后这个方法单独冷却 1 分钟（插件回 `-32003` 也可能只是“后台还在取，几秒后就有”，不能压太久）；`-32029` 按 `retryAfterSec` 只冷却这个方法。新方法的成功或失败都不计入已有方法的连续失败次数。整个插件处于冷却（由已有方法触发）时新方法同样直接返回。契约测试见 `TestMarketV8CooldownIsolated`。

### 8.4 `dataset_source`（v2：宿主定义结构的专题数据集）

两个方法：`dataset.list`（插件支持哪些数据集，以及能不能查历史）与 `dataset.fetch`（按数据集、日期或区间、游标取一页行），参数与返回见 [`dataset_source.schema.json`](plugin-protocol/schema/dataset_source.schema.json)。

- **数据集名与行结构由宿主定义**，见 [`datasets.json`](plugin-protocol/schema/datasets.json)（由 `internal/datasource/dataset.go` 生成）。目前有：`cn.limit_up_pool`（涨停池）、`cn.limit_down_pool`（跌停池）、`cn.limit_break_pool`（炸板池）、`cn.limit_ladder`（连板天梯）、`cn.limit_stats`（涨停强度与晋级统计）、`cn.anomaly_reason`（异动原因）、`cn.board_list`（板块列表）、`cn.board_members`（板块成分）、`cn.financials`（财务报表主要科目，每行一个代码一个报告期）、`cn.financial_indicators`（财务指标，百分比按百分数）。
- 插件不能自造表或字段：宿主不认识的数据集不调用也不展示；行里多出来的字段丢弃；缺必填字段或类型不对（日期、时间、6 位代码、整数、有限数）时整页拒绝；字符串按字段上限截断；单页行数有上限。
- 新增数据集或字段由宿主改 `dataset.go` 并重新生成 `datasets.json`；只追加可选字段才向后兼容。
- 第三方文本（涨停原因、异动原因）进模型前放进不可信分隔块，前端照旧按纯文本渲染。

**宿主怎么调用（T2，`internal/job/ths_sync.go`）**

| 数据集 | 调用方式 | 频率 |
|---|---|---|
| `cn.limit_up_pool` / `cn.limit_down_pool` / `cn.limit_break_pool` / `cn.limit_ladder` / `cn.limit_stats` | `{dataset, date}`，`date` 为要显示的交易日（交易日 09:25 前与休市日为上一交易日），按 `nextCursor` 翻页 | 盘中每 5 分钟；收盘后（15:05 起）取一次定稿；盘外失败 30 分钟后再试 |
| `cn.anomaly_reason`（全市场） | `{dataset, date}`，只在 `date` 是当天时调用 | 同上 |
| `cn.anomaly_reason`（个股区间） | `{dataset, from, to, params: {code}}`，近 30 天 | 打开看盘页时后台补取，同一只 6 小时内一次 |
| `cn.board_list` | `{dataset, params: {category}}`，`category` 依次为 `concept`、`industry` | 每天最多一次，只在盘外 |
| `cn.board_members` | `{dataset, params: {boardId}}` | 跟在板块列表后，每 6 秒一个板块；开盘时中止，收盘后重来 |

- 页面上显示与否只看本进程里的同步结果：提供方已挂载、没有报 `-32001`、这个数据集没有报 `-32002` / `-32004`，并且已经成功同步过一次。库里的旧数据不算数；重启后在第一次同步成功前一律不显示。
- `-32001` 未配置：整个提供方的模块都不显示（首页照旧显示“盘中异动”卡片），2 分钟后再试（插件在本地直接返回，不请求上游）。`-32002` / `-32004`：只隐藏对应的数据集。`-32029` / `-32003`：保留上次结果，这一轮停下。
- 同一个插件同时 `provides` 了 `dataset_source` 与 `stock_source`、又不在 `stocks.sources` 里时，它的日线只作**参考源**：参与数据健康的多源交叉核对（结果标“参考源”），一键补缺只插入本地缺的交易日并记来源，两边数值不一致只提示、不覆盖。
- 署名：提供方是 `ths-finance` 时写“数据由同花顺金融数据 API 提供”，其余写“数据由插件「名称」提供”，由后端给出，前端不写死。

## 9. 示例

- `examples/plugins/csv_source`：v1 指标源（Python）。
- `examples/plugins/baostock_source`：v1 个股扩展示例，自带离线自测 `selftest.py`（CI 会跑）。
- `examples/plugins/py_strategy`：v1 外部策略。本机插件配置把该目录设为 `dir`、`command` 设为 `[python, -I, main.py]` 并重启服务后，可在「策略回测 → 自定义可视化策略 → 策略执行方式」选择 Python 均线策略，在插件管理页修改 `window`。
- v2 的完整假插件见 `internal/plugin/ext/protocol_v2_test.go` 中的 `TestHelperV2Process`，覆盖协商、多角色、全部错误码、`health.check` 与三类新类型的全部方法。
