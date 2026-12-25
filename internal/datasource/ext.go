package datasource

import "context"

// StockExt 是个股日线的扩展字段（OHLC、成交、估值、市值），用于 K 线图与估值走势。
// 不复权价格；字段缺失时为 nil（如亏损股的 PE、来源不提供的字段）。
type StockExt struct {
	Date    string   `json:"date"`
	Open    float64  `json:"open"`
	High    float64  `json:"high"`
	Low     float64  `json:"low"`
	Volume  float64  `json:"volume"` // 股
	Amount  float64  `json:"amount"` // 元
	PETTM   *float64 `json:"peTtm"`
	PB      *float64 `json:"pb"`
	TotalMV *float64 `json:"totalMv"` // 元
	FloatMV *float64 `json:"floatMv"` // 元
}

// VolumeKnown 区分有行情但零成交的交易日和仅有估值等扩展数据的日期。
func (e StockExt) VolumeKnown() bool {
	return e.Open > 0 || e.Volume > 0 || e.Amount > 0
}

// ExtCollector 是个股数据源的可选能力：拉取日线（Bars）时顺带记下扩展字段，由核心取走保存，
// 不为扩展字段额外发请求。
type ExtCollector interface {
	TakeExt() map[string][]StockExt
}

// ValuationProvider 是 ExtCollector 的可选补充：返回 true 表示扩展字段里带 PE(TTM) / PB 等估值。
// tdx 只提供开高低收与成交，不实现它；扩展字段回填只选择实现它且返回 true 的数据源。
type ValuationProvider interface {
	ProvidesValuation() bool
}

// Pinger 是数据源的可选能力：用一次轻量请求确认服务可达（例如本机服务是否已启动）。
// 实现必须短超时、不重试，且不发全市场查询。
type Pinger interface {
	Ping(ctx context.Context) error
}

// ProvidesValuation 判断个股数据源能否在扩展字段中提供 PE / PB。
func ProvidesValuation(s StockSource) bool {
	if _, ok := s.(ExtCollector); !ok {
		return false
	}
	v, ok := s.(ValuationProvider)
	return ok && v.ProvidesValuation()
}

type requestExtKey struct{}

// BarsWithExt 让本次请求直接接收扩展行，不读写日常批量同步共用的扩展缓存。
func BarsWithExt(ctx context.Context, src StockSource, code, from, to string) ([]StockBar, []StockExt, error) {
	var ext []StockExt
	bars, err := src.Bars(context.WithValue(ctx, requestExtKey{}, &ext), code, from, to)
	return bars, ext, err
}

// ReturnRequestExt 只在同步调用 BarsWithExt 时交回扩展行，其余请求仍走批量收集器。
func ReturnRequestExt(ctx context.Context, rows []StockExt) bool {
	out, ok := ctx.Value(requestExtKey{}).(*[]StockExt)
	if ok {
		*out = rows
	}
	return ok
}
