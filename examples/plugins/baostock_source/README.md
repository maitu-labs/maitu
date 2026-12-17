# baostock_source — 可选 Baostock 外部插件示例（P10-A3）

> 接口用法参考 [simonlin1212/a-stock-data](https://github.com/simonlin1212/a-stock-data)（Apache-2.0）SKILL.md §6.5「baostock 估值历史」与 §6.6「baostock 标的基本信息」。

## 用途

可选、零核心侵入的示例：演示外部 Python 插件如何遵循 `docs/plugin-protocol.md`（协议 v1，按行 JSON-RPC 2.0）
按需接入 [baostock](http://baostock.com)，为需要**全 A 历史点时**数据的用户提供：

| 能力 | 方法 | 说明 |
|---|---|---|
| 日频历史估值 + 换手率 + 停牌 + ST | `stocks.ext`（`stock_source` 可选方法） | `{code, from, to?}` → `{rows: [{date, close, turnover, peTtm, pb, ps, pcf, suspended, isST}]}`；不复权收盘价口径（`adjustflag=3`）；`turnover` 为百分数（0.31 = 0.31%） |
| 上市日 / 退市日 / 状态 | `baostock.basic`（**本示例的扩展方法，不在 Protocol v2 方法表中，宿主当前不会调用**） | `{code}` → `{found, name, ipoDate, outDate, listed, type}`；`outDate` 为空表示仍在市 |
| 证券清单 / 日线 | `stocks.list` / `stocks.bars` | 本示例**不提供**，返回 `-32004`「不支持」（日线缺除权乘数，不能进入复权链路） |

- **核心默认行为不变**：核心不依赖 Python，也不会自动安装或启用本插件；宿主当前版本的个股同步只调用 `stocks.list / stocks.bars / stocks.barsBatch`，
  `stocks.ext` 与 `baostock.basic` 供二次开发、自测或后续接入（如点时 ST 过滤、退市剔除、CYQ 换手率交叉核对）使用。
- **财报三表**：参考 SKILL 中未给出 baostock 财报接口的用法规范，本示例按「不臆造接口」原则**未实现**；需要时可参考 SKILL §6.4（新浪三表）或 baostock 官方文档自行扩展为新的扩展方法。
- **不支持北交所**：baostock 服务端拒绝 4/8/92/920 号段，本插件在登录前直接返回参数错误（`-32602`）。

## 安装与启用

1. 在插件实际使用的 Python 解释器里安装依赖（宿主以 `python -I` 启动插件，`-I` 不读取用户级 site-packages，请勿用 `--user` 安装）：

   ```bash
   python -m pip install baostock
   ```

2. 参照 `docs/plugin-protocol.md` 末尾 `py_strategy` 的本机插件挂载方式：在本机插件配置中把目录 `dir` 设为本目录，
   `command` 设为 `[python, -I, main.py]`，然后重启服务。**不要**把它放到个股日线数据源链的前列（它不提供日线）。

3. 运行时需要访问 baostock 服务（需联网）；每次调用独立登录 / 登出，异常路径也会登出。baostock 为匿名接口，不涉及任何口令。

## 离线自测

```bash
python examples/plugins/baostock_source/selftest.py
```

自测注入假的 `baostock` 模块，经 stdin/stdout JSON-RPC 驱动 `main.py`，覆盖：握手、`stocks.ext` 字段归一化、北交所拒绝、
`baostock.basic`、不支持的方法（`-32004`）、日期参数校验，以及未安装 baostock 时的清晰错误。不联网、不需要真实 baostock。

## 局限

- baostock 数据更新与可用性取决于其服务端（通常日终更新），批量拉取请自行控制频率；
- 估值字段负值代表亏损，不能直接排序；`tradestatus=0`（停牌）日应在指标计算前过滤；
- 已退市标的的除权除息三个公开源都不全（见 SKILL §6.6 提示），做复权时需注意。
