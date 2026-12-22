# 验收用假插件

只用于验收截图与体验评审，**不要在正式环境安装**。目录本身是一个本地插件源（`registry.json` + 各插件子目录）。

## us-market-fake（假美股行情）

协议 v2 `market_source`，`markets: ["US"]`。不访问任何网络，价格按代码和时间确定性地生成；
交易日历、提前收盘、夏令时用宿主的 NYSE 规则。美股常规时段内报价与分钟 K 随时间变化，休市时返回最近一次常规时段的收盘价（`session=closed`），口径与正式的 `us-market` 插件一致。
设置里的“标记为延迟的代码”（如 `TSLA`）用来验收“延迟”角标。

0.2.0 起带 v8 的四个能力（财报日、一致预期、资讯、季度财务），数据覆盖已确认、预估、预估区间、新台币和人民币报表、什么都没有这几种，清单见 `v8.go` 开头。两个开关：

- “按 0.1.1 运行”填 `1`：不报这四个能力，验版本错开（Y4、Y11）和回滚后的旧数据；
- “回 -32003 的方法”填 `events.upcoming,estimates.snapshot` 或 `all`：验“取不到”的写法（Y5）和数据健康。

```sh
# 发布镜像是 distroless，只能跑静态二进制（测试机是 arm64）
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o tools/fakeplugins/us-market-fake/plugin ./tools/fakeplugins/us-market-fake
# 在实例停着时登记本地插件源（容器里把本目录只读挂进去），然后启动实例，到“系统 → 插件”安装（未签名，需要勾选确认）
mt plugin add-source -name 验收用假插件 /path/to/tools/fakeplugins
```
