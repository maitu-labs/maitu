package datasource

// A股标准指标。插件声明自己能提供其中哪些，路由由配置决定。
const (
	HS300TREstimatedSource = "estimated"
	// CSIAllAmountProxySource：中证全指成交额拿不到（中证官网 403、东财限流、通达信没有 000985）时，
	// 用通达信国证A指（399317，覆盖沪深京全部 A 股）的成交额代替。两者口径接近但不相同，
	// 只在本地其他来源的成交额缺失或停在 90 天前时使用（有历史时按接缝日比例对齐），按来源单独落库、优先级最低，中证恢复后自动被覆盖。
	CSIAllAmountProxySource          = "tdx-399317"
	CSIAllAmountProxyCode            = "399317"
	CNHS300Close            MetricID = "cn.hs300.close"
	CNHS300TRClose          MetricID = "cn.hs300.tr_close"
	CNHS300PE               MetricID = "cn.hs300.pe_ttm"
	CNBondY10               MetricID = "cn.bond.y10"
	CNCSIAllTurnover        MetricID = "cn.csiall.turnover" // 已停用：示例与默认路由都置空，不取数
	CNMarketAmount          MetricID = "cn.market.amount"   // 已停用：示例与默认路由都置空，不取数
	CNCSIAllAmount          MetricID = "cn.csiall.amount"
	CNMarginBuy             MetricID = "cn.margin.buy_amount"
	CNMarketFloatMV         MetricID = "cn.market.float_mv"
	CNBreadthMA200          MetricID = "cn.breadth.ma200"
)

func init() {
	for _, m := range []Metric{
		{ID: CNHS300Close, Market: "CN", Name: "沪深300 收盘价", Unit: "点"},
		{ID: CNHS300TRClose, Market: "CN", Name: "沪深300 全收益指数", Unit: "点",
			Note: "含成分股分红再投资，用于衡量长期真实复利回报"},
		{ID: CNHS300PE, Market: "CN", Name: "沪深300 市盈率(TTM)", Unit: "倍",
			Note: "用于计算市场整体估值高低分位"},
		{ID: CNBondY10, Market: "CN", Name: "中国10年期国债收益率", Unit: "%",
			Note: "无风险利率基准，与市盈率共同计算股债利差"},
		{ID: CNCSIAllAmount, Market: "CN", Name: "全市场成交额（中证全指）", Unit: "元",
			Note: "用于衡量资金交易热度与杠杆占比"},
		{ID: CNMarginBuy, Market: "CN", Name: "两融融资买入额", Unit: "元", LagDays: 1,
			Note: "交易所次日（T+1）发布"},
		{ID: CNMarketFloatMV, Market: "CN", Name: "A股总流通市值", Unit: "元", LagDays: 1,
			Note: "交易所次日（T+1）发布"},
		{ID: CNBreadthMA200, Market: "CN", Name: "全A站上200日均线占比", Unit: "%", Derived: true,
			Note: "由本地个股日线自动计算（无需外部接口配置）"},
		// 已停用的指标标记为 Deprecated，不在数据页展示；定义与空路由要留着：东财仍声明能提供它们，删掉空路由会重新取数
		{ID: CNCSIAllTurnover, Market: "CN", Name: "中证全指换手率（已停用）", Unit: "%", Deprecated: true},
		{ID: CNMarketAmount, Market: "CN", Name: "沪深两市成交额（已停用）", Unit: "元", Deprecated: true},
	} {
		Define(m)
	}
}
