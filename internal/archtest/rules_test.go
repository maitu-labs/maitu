// Package archtest 只有测试：把 Go 包之间“谁可以依赖谁”锁成一张表，CI 每次都查。
//
// 本文件是规则（分层、每层能依赖谁、现有例外），检查逻辑在 boundaries_test.go，说明见 docs/architecture.md。
package archtest

// layer 是一层：包含哪些包、可以依赖哪些层。没写在 may 里的一律不许。
type layer struct {
	name string
	// pkgs 是仓库内的目录或第三方模块路径；"目录/*" 匹配它下面一级的所有包，精确写出的优先。
	pkgs []string
	// may 是可以依赖的层；同层的包互相依赖也要写上自己。"*" 表示仓库内所有层（第三方库仍要单独写）。
	may []string
	// why 会出现在失败信息里，说明这条边界为什么存在。
	why string
}

// 层名。
const (
	lEntry      = "装配入口"
	lTool       = "验收工具"
	lRepoTool   = "独立工具"
	lWeb        = "接口层"
	lJob        = "任务层"
	lMCP        = "MCP 服务端"
	lAI         = "AI 模型与事实包"
	lAITools    = "AI 只读工具"
	lAIInsight  = "AI 解读"
	lStore      = "存储层"
	lStoreTest  = "存储测试夹具"
	lStoreSvc   = "带存储的服务包"
	lPlugin     = "插件清单"
	lPluginExt  = "插件进程与协议"
	lPluginMkt  = "插件源与安装"
	lBiz        = "业务包"
	lQuote      = "行情引擎"
	lDatasource = "数据源公共层"
	lUpstream   = "上游适配"
	lBase       = "基础包"
	lTDXLib     = "通达信协议库"
	lDBDriver   = "数据库驱动"
)

// layers 覆盖 cmd、internal、tools 下的每一个包；新包没有归层时测试会失败。
var layers = []layer{
	{lEntry, []string{"cmd/mt"}, []string{"*"},
		"cmd/mt 是装配入口，只有它可以依赖所有包"},
	{lTool, []string{"tools/fakeplugins/us-market-fake"}, []string{lBiz},
		"假插件是独立进程，只借用业务包里的市场日历，不碰主程序的存储和接口"},
	{lRepoTool, []string{"tools/repo-cleanup"}, nil,
		"仓库维护脚本和主程序无关，不依赖任何内部包"},
	{lWeb, []string{"internal/web"},
		[]string{lJob, lMCP, lAI, lAITools, lAIInsight, lStore, lStoreSvc, lPlugin, lPluginExt, lPluginMkt, lBiz, lQuote, lDatasource, lBase},
		"HTTP 接口不该认识具体的上游厂商：取数放进任务层或数据源公共层，接口只读结果"},
	{lJob, []string{"internal/job"},
		[]string{lAI, lStore, lStoreSvc, lPlugin, lPluginExt, lBiz, lQuote, lDatasource, lUpstream, lBase},
		"任务层由接口层和 CLI 共用，不能反过来依赖接口层"},
	{lMCP, []string{"internal/mcpserver"}, []string{lAITools},
		"MCP 严格只读：只能通过 ai/tools 的只读工具取数，够不着存储和下单（AGENTS.md 交易安全红线）"},
	{lAI, []string{"internal/ai", "internal/ai/facts"}, []string{lAI, lBase},
		"模型客户端和事实核对不取数，数据由调用方传入"},
	{lAITools, []string{"internal/ai/tools"}, []string{lAI, lBiz},
		"AI 工具严格只读：数据经 Backend 接口由接口层提供，不直接碰存储、任务和下单（AGENTS.md 交易安全红线）"},
	{lAIInsight, []string{"internal/ai/insight"}, []string{lAI, lAITools},
		"AI 解读只读事实包和模型，不依赖任务层和接口层"},
	{lStore, []string{"internal/store"}, []string{lBiz, lDatasource, lBase, lDBDriver},
		"存储层只认识业务包的类型，不依赖使用它的上层"},
	{lStoreTest, []string{"internal/store/storetest"}, nil,
		"只给测试用的开库夹具，不依赖任何内部包，存储包自己的测试也能用；正式代码不许依赖它"},
	{lStoreSvc, []string{"internal/pmtrade", "internal/derived", "internal/derived/*", "internal/importer"},
		[]string{lStoreSvc, lStore, lBiz, lPlugin, lDatasource},
		"这几个服务包可以读写存储，但不能依赖任务层和接口层"},
	{lPlugin, []string{"internal/plugin"}, nil,
		"插件清单和注册表是最底层，不依赖任何内部包"},
	{lPluginExt, []string{"internal/plugin/ext"}, []string{lPlugin, lBiz, lDatasource, lBase},
		"插件宿主只做进程和协议适配，不依赖存储和插件源；依赖方向是 plugin/market → plugin/ext → plugin"},
	{lPluginMkt, []string{"internal/plugin/market"}, []string{lPlugin, lPluginExt, lStore},
		"插件源与安装只管下载、验签和安装记录（安装记录存在 store 里）"},
	{lBiz, []string{
		"internal/backtest", "internal/breadth", "internal/doctor", "internal/engine", "internal/indicator", "internal/indicator/readbar",
		"internal/market", "internal/numfmt", "internal/perf", "internal/pmarb", "internal/pmeval", "internal/pmsim", "internal/pmstrat", "internal/portfolio",
		"internal/quality", "internal/screen", "internal/sim", "internal/strategy", "internal/strategy/*", "internal/valuation",
	}, []string{lBiz, lDatasource, lPlugin},
		"业务包只做计算：不依赖存储、任务、接口和插件宿主，才能在回测、任务、接口里共用并单独测试"},
	{lQuote, []string{"internal/quote", "internal/quote/probe"}, []string{lQuote, lTDXLib},
		"行情引擎自己连行情服务器，不依赖其他内部包"},
	{lDatasource, []string{"internal/datasource"}, nil,
		"数据源公共层定义标准类型和限速，不认识具体厂商"},
	{lUpstream, []string{"internal/datasource/*"}, []string{lDatasource, lPlugin, lTDXLib},
		"每个上游适配包只管一个厂商，厂商之间互不依赖"},
	{lBase, []string{"internal/config", "internal/notify", "internal/notify/*", "internal/webui", "internal/ws"}, []string{lBase, lPlugin},
		"基础包被各层共用，不能依赖业务、存储或更上层"},

	// 第三方库里只管这两类，其余不限制。
	{lTDXLib, []string{"github.com/bensema/gotdx"}, nil, ""},
	{lDBDriver, []string{"modernc.org/sqlite", "github.com/duckdb/duckdb-go"}, nil, ""},
}

// exception 登记一条现有的越界依赖，精确到文件。
type exception struct{ file, target, why string }

// exceptions 恰好等于现状：没登记的越界依赖会失败，登记了但已经不存在的条目也会失败（请删掉那一行）。
// 不要为了让测试通过往这里加新条目；确实需要时在 PR 说明里写清理由。
var exceptions = []exception{
	// 接口层 → 具体厂商的适配包。只冻结现状，发版后再逐个看（方案 v9 4.2 第 2 条）。
	{"internal/web/ai_tools.go", "internal/datasource/csindex", "只用 csindex.Row 类型，拼估值雷达的行数据"},
	{"internal/web/radar.go", "internal/datasource/csindex", "估值雷达现场向中证官网补数，走 csindex 的共享缓存"},
	{"internal/web/crypto_symbols.go", "internal/datasource/binance", "交易对搜索现场拉交易所的现货列表和 24 小时行情"},
	{"internal/web/crypto_symbols.go", "internal/datasource/okx", "同上，OKX 一侧"},
	{"internal/web/crypto_funding.go", "internal/datasource/okx", "只用 okx.InstID 换算合约代码；资金费率请求由本文件自己发"},
	{"internal/web/events_sync.go", "internal/datasource/events", "手动同步事件时用 events.Kind 解析类型参数"},
	{"internal/web/home_myday.go", "internal/datasource/events", "首页“我的今天”用 events.Kind 常量和中文名"},
	{"internal/web/industry_heat.go", "internal/datasource/tdx", "只用 tdx.BoardQuote 类型"},
	{"internal/web/market_cloud.go", "internal/datasource/tdx", "只用 tdx.BoardQuote 类型和市场代码常量"},
	{"internal/web/tdx.go", "internal/datasource/tdx", "只用市场代码常量"},
	{"internal/web/insight_stock.go", "internal/datasource/research", "只用研报、互动问答的结果类型做断言"},
	{"internal/web/intraday.go", "internal/datasource/tencent", "分钟线腾讯备源用 tencent.VolumeToShares 统一成交量单位"},
	{"internal/web/polymarket_builtin.go", "internal/datasource/polymarket", "链接内置预测数据源，并用它的名称常量"},

	// 接口层 → 通达信协议库。这四个文件自己连行情服务器取分钟线。
	{"internal/web/intraday.go", "github.com/bensema/gotdx", "分钟线的通达信连接池"},
	{"internal/web/minute_day.go", "github.com/bensema/gotdx", "取历史分时、日线和除权用的返回类型与 K 线周期常量；连接由 intraday.go 的连接池提供"},
	{"internal/web/minute_day_us.go", "github.com/bensema/gotdx", "美股历史分时走通达信扩展行情"},
	{"internal/web/data_consistency.go", "github.com/bensema/gotdx", "数据一致性检查用 K 线周期常量取分钟线对照"},

	{"internal/ai/insight/insight.go", "internal/store", "读写解读缓存、用量计数"},
	{"internal/plugin/ext/adapters.go", "internal/datasource/csindex", "插件返回的中证指数行情复用 csindex 的行类型和共享缓存"},

	{"internal/datasource/index_fallback.go", "github.com/bensema/gotdx", "官方指数源不可用时，用通达信行情补宽基指数日线"},

	// 同一厂商的兄弟包。
	{"internal/datasource/news/cninfo_notice.go", "internal/datasource/cninfo", "巨潮公告作为一个新闻来源，复用巨潮客户端"},
	{"internal/datasource/tdx/tdx.go", "internal/datasource/tdxfin", "通达信数据源持有专业财务文件的下载客户端"},
	{"internal/datasource/tdx/valuation.go", "internal/datasource/tdxfin", "估值取通达信专业财务文件"},
}
