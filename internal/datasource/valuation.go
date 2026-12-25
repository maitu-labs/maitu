package datasource

import "context"

// 个股估值原料（V-D）。没有 stockdb 时，个股估值由核心用本地不复权收盘价 × 股本、财报推算：
// 数据源只负责提供“股本变迁”和“按报告期的财报摘要（带公告日）”，计算口径统一在 internal/valuation。
// 数据源在插件清单 capabilities 中声明 "valuation"，并实现 ValuationSource。

// ShareChange 是一条股本记录（股）。Bonus>0 的是送转 / 配股除权事件：从该日起股本按 (1+Bonus) 倍计，
// 直到下一条股本记录（新股上市登记通常晚于除权日一个交易日）；此时 Total / Float 为 0。
// 除权除息事件同时带每股派现 Cash，保存时另记为现金分红（选股的股息率），不影响股本。
type ShareChange struct {
	Date  string  `json:"date"`
	Total float64 `json:"total"` // 变动后总股本
	Float float64 `json:"float"` // 变动后流通股本（A 股流通部分）
	Bonus float64 `json:"bonus"` // 每股送转 + 配股比例
	Cash  float64 `json:"cash"`  // 每股派现（元，税前）；只用于股息率，不影响股本
}

// FinReport 是一只股票一个报告期的财报摘要。净利润为报告期累计值（一季报为 1–3 月、半年报为 1–6 月……）。
type FinReport struct {
	KnownOn         int // 仅本地留存的更正版本指定实际可用日（YYYYMMDD，次日生效），0 时按公告日判断
	Code            string
	Period          string   // 报告期 YYYY-MM-DD（季末）
	Published       string   // 公告日 YYYY-MM-DD；未知时为空（按法定披露截止日处理）
	NetProfitParent *float64 // 归属于母公司所有者的净利润（元，累计）
	EquityParent    *float64 // 归属于母公司普通股股东的权益（元）：归母股东权益 − 其他权益工具（优先股、永续债）
	TotalShares     *float64 // 报告期末总股本（股），股本记录缺失时备用
	// 以下为财务指标（百分点，口径与东财数据中心一致：加权 ROE、归母净利润同比、营业收入同比、资产负债率），
	// 写入 stock_fundamental 供选股的财务因子与预设使用；缺失时为空。
	ROE, ProfitYoY, RevenueYoY, DebtRatio *float64
}

// FinFile 是一个报告期的财报文件（全市场）。Hash 变了才需要重新下载。
type FinFile struct {
	Name   string
	Period string
	Hash   string
	Size   int64
}

// ValuationSource 是估值原料数据源。
type ValuationSource interface {
	Name() string
	// FinFiles 列出可下载的报告期文件（按报告期升序；不含尚无数据的空壳）。
	FinFiles(ctx context.Context) ([]FinFile, error)
	// FinReports 下载并解析一个报告期文件。
	FinReports(ctx context.Context, f FinFile) ([]FinReport, error)
	// ShareChanges 返回一只股票的全部股本记录（含送转除权事件），按日期升序。
	ShareChanges(ctx context.Context, code string) ([]ShareChange, error)
}

// ShareCollector 是个股数据源的可选能力：拉取日线时顺带记下的股本记录（不额外请求），由核心取走保存。
// 每只股票给出的是完整记录，保存时整体替换该股票的旧记录。
type ShareCollector interface {
	TakeShares() map[string][]ShareChange
}
