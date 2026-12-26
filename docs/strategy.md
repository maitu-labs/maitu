# 策略注册表：对象模型、内置目录与接口

> v6-W2。对用户只有一个词：**策略**。对代码只有一种对象：策略信封。代码在 `internal/strategy/registry`（纯函数：内置目录、白话说明、版本、对齐）、`internal/store/strategy.go`（存储）、`internal/web/strategies.go`（接口与后台摘要队列）。
>
> 注意：`internal/strategy`（上一层）是温度计的“打分插件”，和这里的“策略”不是一回事，注册表不依赖它。

## 1. 一个信封、四种引擎

```
Strategy {
  key          "builtin:<slug>" | "cs:<id>" | "mf:<id>" | "thermo:<sid>"   // 稳定不变；改参数不换 key
  kind         thermo | rule | rotation | multifactor                    // 决定用哪套引擎
  kindLabel    大盘择时 | 条件择时 | 轮动 | 多因子
  source       builtin | user | ai                                       // 决定能不能改、怎么标
  name, summary                                                          // summary 是服务端从 spec 确定性生成的一句白话（条件择时、轮动与一句话建策略共用 backtest.SummarizeCustomSpec / SummarizeRotationSpec）
  description                                                            // 仅原模板：原有介绍
  formula                                                                // 仅内置：公式文本
  execution                                                              // 成交与成本口径，如“下一交易日收盘成交 · 单边万 5”
  target       {kind, code, name, codes[]}                               // rule：一只证券或指数；rotation：标的池；multifactor：全市场
  spec                                                                   // 仅单条接口返回，按 kind 取现有结构
  specVersion                                                            // 见第 3 节
  uses         ["thermo"] | []                                           // 规则里引用了大盘温度或估值分位
  editable, copyable, homeable, hidden, home, homeStale
  origin       {type: template|copy|ai, from, text, model, generatedAt, dataTo} | null
  backtest     {available, reason, from, to, split, cagr, benchCagr, oosCagr, oosBenchCagr, maxDD, trades, turnover, benchmark, dataTo, computedAt} | null
  check        体检结果（W4a）| null
  live         上线记录（W1b / W3）| null
  bindings     [{accountId, accountName, allocPct, mode}]
  pending      true 表示摘要正在后台排队计算
}
```

| kind | 界面上叫 | spec 是什么 | 引擎 | 存在哪 |
|---|---|---|---|---|
| `thermo` | 大盘择时 | `engine.Params`（含 `position.rule`） | `job.LoadDays` + `engine.RunSignals` + `backtest.Run`，取对应的持仓线 | 内置在代码里；用户的在 `strategy_thermo` + `param_set` |
| `rule` | 条件择时 | `backtest.CustomSpec`（不含 `rotation`） | `Runner.RunCustomBacktest` | `custom_strategy` |
| `rotation` | 轮动 | `backtest.RotationSpec`（不套 `CustomSpec`） | `Runner.RunRotationBacktest` | `custom_strategy`（`spec_json` 里是 `{"rotation":…}`） |
| `multifactor` | 多因子 | `backtest.MultiFactorSpec` | `Runner.RunMultiFactorBacktest` | `multifactor_strategy` |

约定：

- 比率一律是小数（`0.05` = 5%）。**没算出来的数字是 `null`，不写 0。** 算过但数据不够时 `backtest.available=false` 并在 `reason` 写原因。
- `bindings` 读旧的跟随列 `sim_account.follow_strategy_id`（`allocPct` 记为 1）；W1b 的 `sim_binding` 表存在时一并读取。
- AI 来源（`source=ai`）只能是 `rule` 或 `rotation`，不得带外部插件或加密标的；复制 AI 策略得到的副本仍是 `source=ai`。

## 2. 内置目录

内置策略只写在代码里（`internal/strategy/registry/builtin.go`），不入库，用户删不掉也改不坏，接口按下表的固定顺序返回。策略库页面给每条写一句结论（可以跟 / 只供参考 / 不建议），规则在 `web/src/strategyVerdict.ts`，只用接口已有的字段算；默认按结论排序，“不建议”的内置策略折叠。

| key | 名称 | kind | 能否复制 | 能否设为首页在用 | 公式 |
|---|---|---|---|---|---|
| `builtin:thermo-valuation` | 估值档持仓 | thermo | 能 | 能（新装默认） | 进便宜档 → 1；进昂贵档 → 0；其余维持；初始 0（`engine.ValuationWeights`） |
| `builtin:thermo-layered` | 估值底仓 + 温度计加减仓 | thermo | 能 | 能 | `clamp(底仓(估值档) + 最近信号方向 × 步长, 0, 1)`（`engine.LayeredWeights`） |
| `builtin:thermo-signal` | 温度计信号持仓 | thermo | 否（只作参照） | 否 | `BUY_DIP` 且非观察级 → 1；`SELL_PEAK` → 0；其余维持 |
| `builtin:ma200` | 200 日均线择时 | rule | 能 | — | `close > SMA(close, 200) → 1，否则 0` |
| `builtin:phased-dip` | 越跌越买 · 分批建仓 | rule | 能 | — | — |
| `builtin:turtle-breakout` | 海龟突破 + 移动止盈 | rule | 能 | — | — |
| `builtin:dual-ma` | 经典双均线趋势跟踪 | rule | 能 | — | — |
| `builtin:rsi-dip` | RSI 超跌反弹波段 | rule | 能 | — | — |
| `builtin:thermo-val` | 大盘温度 + 估值双击择时 | rule | 能 | — | — |
| `builtin:macd-boll` | MACD 金叉 + 站上 60 日均线 | rule | 能 | — | — |
| `builtin:rotation-size-momentum` | 大小盘动量轮动 | rotation | 能 | — | — |
| `builtin:rotation-all-weather` | 股债金全天候动量 | rotation | 能 | — | — |
| `builtin:rotation-dividend-growth` | 红利＋成长双轮驱动 | rotation | 能 | — | — |

说明：

- 3 条温度计内置策略：`thermo-valuation` 用 `engine.CalibratedParams()`，`thermo-layered` 用 `engine.LegacyCalibratedParams()`（只差 `position.rule`），`thermo-signal` 取 `backtest.Run` 的“温度计信号持仓”线。库里参数等于这两组内置参数的 `param_set` 行显示为内置，不进“我的”。
- 6 条条件择时模板原是 `GET /api/custom-strategies` 的 `templates`，现在与 `builtin:ma200` 一样默认在信号后的下一交易日收盘成交。已复制或保存的策略保留原成交时间。若使用当日完整数据按当天收盘价成交，回测可能偏乐观。v6-W7 起旧接口不再提供模板，内置策略只从 `/api/strategies` 读。3 条轮动模板原在 `web/src/pages/strategy/backtest/RotationStrategy.tsx`。
- **“买入持有”不是策略，是基准**，不在目录里。
- 卡片摘要与 compare 里，温度计策略按“下一交易日收盘成交、单边万 5”回测，和 `builtin:ma200` 同口径。

### builtin:ma200 与旧 ma200 线的对照

`builtin:ma200` 走条件择时引擎（`price_ma gt 200` 买、`price_ma lt 200` 卖），和用户复制出来改成 120 的副本是同一套算法。对照测试 `internal/strategy/registry/builtin_ma200_test.go` 用 2010 年起的合成行情（统计起点前有 4 年预热），在同样的成交延迟（1）和成本（单边万 5）下比较它和 `backtest.Run` 里旧的 `ma200` 线：2014 年以来年化差不超过 0.3 个百分点，逐日持仓方向至多差 3 天。已知的口径差只有两处：旧线在统计首日按前一日信号直接建仓且不计成本，条件择时引擎从第二个交易日起成交；收盘价恰好等于均线时旧线空仓、条件择时维持原仓位。

## 3. specVersion 与 uses

- **存储里的 spec 版本**（`custom_strategy.spec_version`、`strategy_version.spec_version`）是“对 spec 重新编码后”的 sha256 前 12 位；温度计策略就是 `engine.Params.Version()`。库里的 `spec_json` 不因此改写（`sim_follow` 按 `spec_json` 逐字节比对提案）。
- **信封里的 `specVersion`** = 存储版本；`uses` 含 `thermo` 的非温度计策略再拼上首页在用参数的版本：`<spec 哈希>-<首页参数版本>`。换了首页在用的参数，这类策略的回测会跟着变，卡片摘要缓存（按信封 `specVersion` 存）随之失效；但不会多出一条“版本”，因为没人保存。
- `uses=["thermo"]`：温度计策略本身，以及买入或卖出条件里有 `thermo`（大盘温度）或 `valuation`（大盘估值分位）的条件择时。`activate` 影响清单里的“N 条策略用到大盘温度”用的是同一个函数（内置策略也算）。
- “我的策略”的上线记录按策略和当前 `specVersion` 分组，各观察期分别统计。到期次数 `matured`、命中次数 `hits`、参与命中判断的次数 `hitN` 和可比次数 `excessN` 各自计数。命中判断满 30 次才显示命中率。超额非空的记录满 30 次才给平均超额和结论，真实零值计入，平均值恰好为零写持平。单标的转满仓只计方向。轮动对照标的池等权，多因子对照沪深300 全收益。观察期可能重叠，信号收益与模拟成交损益分开看。

## 4. 存储与迁移

所有改动都是加法，迁移在启动时自动跑（挂在 `migrateCustomStrategy` / `migrateMultiFactor` 末尾），可以重复执行。

| 表 | 变化 |
|---|---|
| `custom_strategy` | 加列 `source`（默认 `user`）、`origin_json`（默认 `{}`）、`spec_version`、`track_only`（默认 0；方案 4.3 里“只记录”方式的开关，本包只加列、随备份导出导入，不读它；W1b 若改用 `sim_binding.mode='track'`，W7 清理这一列的读写说明） |
| `multifactor_strategy` | 加列 `source`、`origin_json` |
| `param_set` | 不改结构 |
| `strategy_thermo` | `sid` 主键、`name`、`version`（指向 `param_set`）、`created_at`、`updated_at`：用户温度计策略的稳定身份。保存修改时新增一行 `param_set`，指针移过去；首页在用的仍是旧版本，信封 `homeStale=true` |
| `strategy_pref` | `key` 主键、`hidden`、`updated_at`：任一策略（含内置）的隐藏状态 |
| `strategy_version` | `(key, spec_version)` 主键、`spec_json`、`note`、`origin_json`、`created_at`；触发器禁止 UPDATE / DELETE |
| `strategy_stat` | `(key, spec_version)` 主键、`data_to`、`backtest_json`、`check_json`、`computed_at`：卡片摘要缓存，可随时重算 |

对账（`Store.SyncStrategyRegistry`）：迁移时执行一次；列表接口调用 `SyncStrategyRegistryIfChanged`，先在只读连接池上算源表（`custom_strategy`、`multifactor_strategy`、`param_set`、`strategy_thermo`）的廉价指纹，和上次对账后一样就跳过，GET 不写库。旧写入口（`/api/custom-strategies`、`/api/params`、`/api/multifactor/strategies`、工作区恢复）仍在用，对账负责补齐：

1. `custom_strategy` 缺或错的 `spec_version` 按当前 spec 补上，并在 `strategy_version` 里补一行（已有则不动）。多因子方案同样补版本。
2. 既不是内置默认值、也不是现有某条温度计策略当前或历史版本的 `param_set` 行，各补一行 `strategy_thermo`（`sid` 取当时的 `version`）。指向已删除参数集的身份被清掉。
3. 已删除策略留下的隐藏状态和摘要缓存被清掉（多因子方案的 id 删除后可能复用，版本列表按方案创建时间过滤）。

工作区备份（`WorkspaceVersion` 仍为 1，新字段都是可选的，旧备份恢复时取默认值）：单标的 / 轮动策略带上 `source`、`origin`、`trackOnly`、`hidden`；参数集带上它对应的温度计策略名 `strategy` 和 `hidden`；顶层 `hiddenBuiltins` 记已隐藏的内置策略。用户策略的 id 换机后会变，所以隐藏状态跟着条目走，恢复时换成新 key；恢复的策略在 `strategy_version` 里留第一版，历史版本不随备份迁移。

## 5. 接口

旧接口 `/api/custom-strategies`、`/api/multifactor/strategies`、`/api/params` 保留，行为不变。

| 接口 | 作用 |
|---|---|
| `GET /api/strategies?hidden=0\|1` | 列表：`{items, hiddenCount, dataDate, homeVersion}`。默认不含已隐藏的；`hidden=1` 时一并返回（`hidden=true`）。**不同步跑回测**：摘要没算出来时 `backtest` 为 `null`、`pending=true`，后台单线程排队计算 |
| `GET /api/strategies/{key}` | 单条，含完整 `spec`、`formula`、`uses` |
| `GET /api/strategies/home` | 首页在用的那条，字段同上；今日页“仓位建议”的依据用它，和策略库卡片是同一份数据。没有对应的策略时 404 |
| `POST /api/strategies` | 新建：`{kind, name, spec, description?, origin?}`，返回 `201 {key, strategy}`。服务端按 kind 校验 spec；`thermo` 的 spec 以内置参数为底合并（只传改动的字段即可）；`origin.type=ai` 时 `source=ai` |
| `PUT /api/strategies/{key}` | 修改：`{name?, spec?, description?, note?}`。内置返回 403；不能改 kind；spec 变了就写一行 `strategy_version`（`note` 写进版本备注） |
| `DELETE /api/strategies/{key}` | 删除。内置 403；首页在用、开着跟随或绑定、有待成交的带标记委托、名下还有持仓的 409 并说明（见下文“删除保护”） |
| `POST /api/strategies/{key}/copy` | 复制成用户策略（可带 `{name}`，默认“原名（副本）”），`origin={type:copy, from:key}`，返回 `201 {key, strategy}`。`builtin:thermo-signal` 返回 403 |
| `PATCH /api/strategies/{key}/pref` | `{hidden}` |
| `GET /api/strategies/{key}/versions` | `{key, specVersion, dataDate, versions:[{specVersion, current, note, origin, createdAt, spec, backtest, stale}]}`（旧的在前；每版的回测摘要取自 `strategy_stat` 里这一版最近算过的一条；`stale=true` 表示它是按旧数据日期算的，界面要标出来，不要和当前版直接比数字） |
| `POST /api/strategies/compare` | `{keys[1–6], benchmark?, from?, to?, costBps?, execLag?}` → `{from, to, dates, series[], benchmark, benchmarkLabel, note}`。每条用自己的引擎跑（全进程最多 2 个引擎并发，整个请求 90 秒、含多因子时 170 秒超时，超时或失败的那条单独写 `error`）；按共同日期区间对齐、起点归一，`from`/`to` 是实际区间，各条自己的区间在 `ownFrom`/`ownTo`，区间不同时 `note` 写明。`benchmark` 为空时用第一条策略的标的买入持有，否则是指数代码 |
| `POST /api/strategies/{key}/activate` | 仅 thermo。不带 `confirm` 时返回 `{impacts[5], alreadyHome, homeVersion, version, activated:false}`；带 `{"confirm":true}` 才设为首页在用并重算得分与信号 |

影响清单 `impacts[]`（`{id, text, items?}`）：`home` 首页仓位建议、`portfolio` 持仓页“按首页建议调整总仓位”、`push` 收盘后的底部 / 顶部信号、估值档推送以及带温度条件的告警、`strategies` 有 N 条策略用到大盘温度（`items` 列出名称）、`live` 信号表现里仓位、择时两行的上线记录按新版本另计（现有记录保留，切回来接着累计）。

### 删除保护

新接口 `DELETE /api/strategies/{key}` 和旧接口 `DELETE /api/custom-strategies/{id}`、`DELETE /api/multifactor/strategies/{id}` 走同一套存储层检查（`Store.StrategyInUse`，在 `DeleteCustomStrategy` / `DeleteMultiFactorStrategy` 里、持有模拟盘下单锁时执行），不满足时返回 `*StrategyInUseError`，web 层转成 409 和白话原因（写明账户和证券，名称 + 代码）：

1. 有模拟账户开着跟随（`sim_account.follow_strategy_id`）或绑定（W1b 的 `sim_binding`，表存在时）；
2. 有带这个策略标记、还没成交的委托（成交后同样会变成没人管的仓位）；
3. 策略在任何模拟账户名下还有持仓，口径与调仓相同（`sim.StrategyHoldings`：带标记的已成交委托回放，按除权乘数折算，手工卖出后按比例压缩）。

多因子方案的主键不是自增的，删除后 id 会被新方案复用；有了这层保护，名下还管着持仓的方案删不掉，新方案也就拿不到它的 id。

### 回测统计口径

- 条件择时和插件回测的股票、场内基金共用成交限制。默认初始资金 100 万元，按 100 股或份取整。已知零成交量时不撮合，收盘封涨停不能买，封跌停不能卖。条件择时分批减仓累计到整手或目标为零时才报单，跌停时不足一手的减仓不会传给跟随账户，冷却从成交日算起。撤单在图中单独标出，不计入收盘买卖信号。
- 条件择时按实际成交日计算冷却间隔，补仓跌幅以上一次买入成交价为准。逐轮收益为（累计卖出净收入 + 余仓市值）÷ 累计含费买入支出 − 1。止盈止损仍按剩余持仓均价判断。
- 平仓轮次、胜率和盈亏比按清仓日归属样本。跨分界清仓的交易标记为 `crossSplit`，期末持仓标记为 `open`，只列估值。大盘择时的样本内信号统计只使用分界前已到期的前瞻收益与最大不利波动。
- 条件择时、插件和轮动回测的分段年化至少需要 26 个净值点。条件择时、轮动和多因子体检也用这一门槛。样本外天数不足时，年化与差额返回 `null`，样本外一项未通过。

### 卡片摘要缓存

- `strategy_stat.spec_version` 在信封版本前加计算口径前缀 `v2:`，读取时去掉。旧口径的摘要和体检不再使用。需要体检的自动模拟策略在服务启动后优先重算，重算期间暂按提案审批处理，其余策略打开策略库时重算。自动跟踪只有摘要、没有体检时仍需补算。多因子同一版本遇到相同原因连续失败两次后，等数据或策略更新才自动再试。手动重新体检可以提前重试。其他策略排队繁忙或体检超时后，分别等待 2 秒和 30 秒再试，仍未完成则在交易日 14:30 补试。策略版本、上线记录、持仓和成交记录均保持原样。
- 数据日期 = 全市场日线与沪深300 指数日线里较新的一天（`Store.StrategyDataDate`）。缓存行的 `data_to` 和它不同就算过期。
- 后台只读本地数据（`refresh=false`，不联网补数）；外部插件策略不在后台跑。算不出来的也写一条 `available=false` 的摘要，除了自动跟踪缺少体检外，同一数据日期内不再重试。
- 体检结果由 W4a 写入 `check_json`（`Store.SaveStrategyCheckStat`）；数据日期变了，旧体检作废。
- 队列只有一个工作者，经 `Runner.Go` 启动，登记在 Runner 生命周期里：进程关停时 ctx 取消，正在跑的引擎随 ctx 退出，排队的不再处理。
- 不和数据同步抢连接：每算一条前看 `Runner.Current()`，有同步或收盘打分任务在跑就每 15 秒再看一次，等它结束再算（同步与重算会争 CPU 和磁盘；CGO=0 时分析库是 SQLite，读写虽已分开，同步期间插队仍会拖慢同步）。没有任务时，它和用户请求一样排队取分析库连接，最多占一个。
- 第一次打开列表时 13 条内置策略约 1 分钟算完；多因子策略单条最长 10 分钟。
- v7：队列里快的先算（多因子排到最后）；排队期间数据日期变了的任务按新日期重新排队。数据日期前进后，列表先挂同一版本、上一个数据日期的摘要（`pending=true`，摘要的 `dataTo` 是旧日期），同步进行中时带 `pendingNote`。`POST /api/strategies/{key}/stat`“立即计算”不经队列、不等同步，20 秒内算完返回信封，否则回 202 后台接着算。
- v7：多因子的摘要和体检在同一个任务里算——原方案那次回测给摘要，体检只多跑一次成本加倍（只翻倍佣金与滑点，印花税不动，封顶 200bp），3 项：交易次数（只数候选股不少于持股数 2 倍的调仓期，口径同轮动）、样本外（2021-01-01 起对比沪深300 全收益，含分红）、成本加倍。`POST /api/strategies/check` 带多因子的 key 时返回当前版本的有效体检。即使摘要已算好，缺体检也单独排队。同一任务只排一次，已排队回 202，基准缺数或队列已满等无法排队的情况回 409 并说明原因。不带 key 回 400。编辑页可点“重新体检”。等待时只查询 `GET /api/strategies/{key}?check=1`，最多 5 分钟。排队、计算、结束和失败分别返回 `queued`、`running`、`done` 和 `failed`，失败附原因。

多因子回测、选股、策略库和信号表现共用样本门槛。至少有 250 个交易日，且至少 12 个调仓期的候选股达到持股数的两倍。样本不足只给原因，不判输赢。信号表现按调仓期数展示。旧版内置方案摘要按本地交易日历补天数，无需回测。旧多因子策略里给出成绩但没有记录有效期数的摘要，在后台更新后再展示。沪深300 全收益缺口只影响与缺口重叠的区间。

## 6. 选股页的内置方案

选股页先列出按相同条件和排序回测、区间相对沪深300 全收益（含分红）的年化超额超过 0.1 个百分点的方案，按年化差从大到小排列。其他方案在“更多方案”中。结论与策略库共用判断规则，回测跑赢也可能只供参考。没有到期记录时不显示上线进度。

| 方案 | 页面与每期历史截面共用的条件（市值单位为亿元） | 排序 |
| --- | --- | --- |
| 高股息、走势稳 | 市值 ≥50，股息率 ≥3%，20 日年化波动率 ≤25% | 股息率降序 |
| 赚钱多、增长快、还不贵 | 市值 ≥50，ROE、净利润同比均 ≥10%，PE 0–25，负债率 ≤65% | 净利润同比降序 |
| 便宜的大公司 | 市值 ≥200，PE 0–15 | PE 升序 |
| 估值在自己 5 年低位 | 市值 ≥100，PE ≥0，5 年 PE 分位 ≤20% | 5 年 PE 分位升序 |
| 大盘股走强 | 市值 ≥100，站上 200 日均线 | 20 日涨幅降序 |
| 股价低于净资产 | 市值 ≥50，PE ≥0，PB 0–0.8 | PB 升序 |
| 近期最强的 ETF | 页面筛场内基金，组合回测只覆盖 A 股，无法比较 | 页面按 20 日涨幅降序 |

股票方案取近 3 年，按当时可用的数据在首日和月末选前 10 只等权持有。同值按代码升序，不额外剔除 ST。次日收盘成交，停牌或涨跌停可能无法成交，单边成本 10 个基点，卖出另收 5 个基点印花税。复牌按上一有效前收和复权乘数判限，前收缺失时不买入，原目标份额留作现金。库里可能缺少已退市股票，财报用的是更正后的数，历史 ST 按现在的名称判断，实际结果可能更差。回测至少覆盖 250 个交易日，且至少 12 期各有 20 只候选才给出年化结论。财报、估值和分红覆盖有限，缺少筛选字段的证券不入选。

年化差是组合和沪深300 全收益（含分红）在同一区间的复合年化收益率之差，正负 0.1 个百分点以内含边界算持平。上线后每天收盘记录前 10 只，另算 20 个交易日后的表现。方案旁的因子链接指向 A 股因子研究，比较排名前后各 20% 的组合，区间和对照都可能不同。动量研究结合 20 日、60 日涨幅，不能直接用来判断只按 20 日涨幅排序的方案。

选中有完整同口径回测的股票方案（包括“更多方案”里的），点“按原方案复算”进入策略编辑页。点“运行回测”，展开“逐期调仓明细”可看每期名单、名次和权重。复算沿用卡片的区间、筛选条件、原排序、调仓频率和费用，参数固定。历史数据补齐或订正后，结果可能变化。

想知道落后时要等多久，可以在复算结果看“相对沪深300 全收益”和“分年度”。六套股票方案算好近三年后，后台从 2015 年起按同样规则连续回测，若指数实值有缺口就从最后一个缺口之后开始。逐期名单和长区间摘要存在本地。页面标明实际起止日期，仍按近三年排名。切回“只看本次区间”可和净值图核对。自选多因子按本次回测区间统计，月度调仓且不带选股筛选时可用“从 2015 年看”设置起始日。

完整年度按组合扣费收益率减去同期沪深300 全收益率判断胜负，正负 0.1 个百分点以内含边界算平。以交易日历核对每年的首末交易日。首年从实际首日收盘起算，此后用上年末收盘作基点，缺上年末净值时仅显示本年片段。最长落后时间按组合净值除以指数净值，数连续低于前高的交易日，收复当天不计，折合一年按 242 个交易日。首尾不足整年的部分只计天数。整年没有交易日、没有候选股，或有启用因子全年无法排名，该年不计胜负，也不跨过它累计落后天数。

保存后可在模拟盘跟踪。保存的回测区间固定，跟踪按最新完整收盘数据计算目标。策略跟踪按调仓节奏记录目标变化，与选股方案每天记录的前十名分开统计。“另用因子打分”会以筛选条件新建普通多因子策略，排序与费用等参数可以自行调整。已有的多因子策略即使筛选条件与内置方案相同，也继续按原先的权重打分。

“信号表现”中的“择时信号”推送默认关闭。只有操作这一行的开关才会在 `meta` 中写入 `notify.track.timing`。原来明确设为 `on` 或 `off` 的保持原值，未设置的按关闭处理。接收择时推送还要打开通知设置中的总开关并配置渠道。估值档切换仍由总开关控制。

多因子回测（含选股条件回测、体检和策略对比里的多因子）同一组参数、同一份数据只算一次：结果留在内存里（最多 16 份、合计 32MB，重启后重算），再次请求直接返回，不进计算队列。下面任何一项变了都重算：校验后的方案参数；口径版本 `PresetBacktestVersion`；行情库版本 `ScreenerBacktestVersion`（日线、估值、财报、分红、除权修正任一次写入，以及全收益序列）；交易日历修订号和区间内实际用到的交易日与对照点位；股票清单、退市日、简称与主行业。筛选条件用到自选、当前行业 / 板块名单或名称关键字的方案不留结果。选股页“重新计算”不用留着的结果。

带筛选条件的回测，全部调仓日的选股截面共用一遍取数（`internal/store/screener_panel.go`）：按证券读整段日线、估值和成交，在内存里逐个调仓日取出当天该看到的行，逐列计算和选股页历史截面是同一段代码；近 5 年分位、股息率只在条件用到时才读。内置方案的逐期结果存在 `preset_screen_step`，后台重算和选股页点内置方案共用。改任何一边的取数口径，`TestScreenerPanelMatchesSnapshot` 会逐列比对出差别。

选股和多因子回测、体检、上线战绩统一用沪深300 全收益（含分红）作对照。价格指数只提供交易日历。全收益只读中证发布的实值，回测期间缺一天就说明缺失日期，上线战绩和历史截面要求起止日均有实值，缺失时不计算超额。手动指定的对比指数仍按所选价格指数（不含分红）展示。更新后保留原始信号，旧摘要、体检和相关上线成绩失效并重算，重算期间显示“规则更新，正在重算”。

升级时保留已有版本的选股快照、因子研究和内置方案逐期名单。多因子至少需要 250 个交易日、12 个有效调仓期，样本不足时不评级，也不允许自动模拟。缺少行情版本或样本信息的多因子策略摘要和体检，自动模拟绑定的在后台优先更新，其他的打开策略库时才排队。每条跑原方案和成本加倍两次，通常几十秒到几分钟，另加排队时间。其他策略不因此重算。

最近 30 天的行情有变化时，摘要和体检继续显示实际截止日，后台按需更新，同日补数也可再算。更早的行情有更正时，旧数字只供查看，暂不判断能否跟踪。相同数据重复写入不会推进版本。行情写入前先登记待更新范围，异常中断后下次启动先恢复版本。点“重新回测”会跳过已完成的任务，只与排队或运行中的同一次计算共用进度。
