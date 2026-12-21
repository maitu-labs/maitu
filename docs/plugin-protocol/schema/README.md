# 插件协议 JSON Schema（v2）

协议正文见 [`../../plugin-protocol.md`](../../plugin-protocol.md)。这里的 Schema 使用 JSON Schema 2020-12，每个方法的参数和返回值都放在对应文件的 `$defs` 里，键名是 `<方法名>.params` / `<方法名>.result`，并带 `examples`。

| 文件 | 内容 |
|---|---|
| `manifest.schema.json` | `plugin.json` 清单（含 v2 字段 `protocolVersion`、`minHostVersion`、`provides`、`markets`、`maxBatch`）|
| `rpc.schema.json` | JSON-RPC 2.0 请求、响应、错误，以及 v2 标准错误码 |
| `lifecycle.schema.json` | `initialize`（含版本协商）、`shutdown`、`health.check` |
| `market_source.schema.json` | 非 A 股市场包：`market.meta`、`market.calendar`、`securities.list`、`securities.search`、`quotes.snapshot`、`bars.daily`、`bars.intraday`、`corporate.actions`、`fundamentals.snapshot`，以及 v8 新增的 `events.upcoming`、`estimates.snapshot`、`news.list`、`financials.quarterly` |
| `dataset_source.schema.json` | 专题数据集：`dataset.list`、`dataset.fetch` |
| `datasets.json` | 宿主定义的数据集及行结构（由 `internal/datasource/dataset.go` 生成，测试会比对）|
| `news_source.schema.json` | 外部新闻源：`news.fetch` |

主仓库的测试（`internal/plugin/ext/schema_test.go`）会把这些 Schema 里的 `examples` 解码进宿主的 Go 结构体（不允许未知字段），并比对清单字段与 `datasets.json`，防止文档和代码再次脱节。插件仓库 [`market-thermometer-plugins`](https://github.com/mistquay/market-thermometer-plugins) 的 `sdk/schema/` 保存同一份 Schema，CI 逐个比对这里每个 `.json` 的哈希，所以改 Schema 时两边要一起改（先合主仓库，再把文件原样拷进插件仓库）。

插件源索引 `registry.json` 的 Schema（schema 2）只在插件仓库：[`sdk/schema/registry.schema.json`](https://github.com/mistquay/market-thermometer-plugins/blob/main/sdk/schema/registry.schema.json)。
