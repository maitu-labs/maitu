package screen

import (
	"net/url"
	"reflect"
)

// Preset 是内置选股方案（与选股页 web/src/screenerPresets.ts 的 PRESETS 同 id、同条件、同白话名）。
// 信号战绩按 id 记录每天收盘后的前 N 只，历史回测按同样的条件与排序取前 N 只。
type Preset struct {
	ID    string
	Label string
	Query url.Values // 在选股页默认条件（kind=stock、mvMin=50、sort=mv、desc=1）上覆盖
	// Factor 是关联的研究因子，不用于回测排序；空表示不支持回测（例如 ETF）。
	Factor string
}

// presetDefaults 与 web/src/screenerFilters.ts 的 SCREENER_INIT 一致（只列非空项）。
var presetDefaults = url.Values{"kind": {"stock"}, "mvMin": {"50"}, "sort": {"mv"}, "desc": {"1"}}

func q(pairs ...string) url.Values {
	out := url.Values{}
	for k, v := range presetDefaults {
		out[k] = append([]string(nil), v...)
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		out.Set(pairs[i], pairs[i+1])
	}
	return out
}

// Presets 是全部内置选股方案。
var Presets = []Preset{
	{ID: "dividend-low-vol", Label: "高股息、走势稳", Factor: "dividend",
		Query: q("divYieldMin", "3", "vol20Max", "25", "sort", "divYieldTtm", "desc", "1")},
	{ID: "garp", Label: "赚钱多、增长快、还不贵", Factor: "growth",
		Query: q("roeMin", "10", "profitYoYMin", "10", "peMin", "0", "peMax", "25", "debtRatioMax", "65", "sort", "profitYoY", "desc", "1")},
	{ID: "big-value", Label: "便宜的大公司", Factor: "value",
		Query: q("kind", "stock", "mvMin", "200", "peMin", "0", "peMax", "15", "sort", "pe", "desc", "0")},
	{ID: "low-pct", Label: "估值在自己 5 年低位", Factor: "value",
		Query: q("kind", "stock", "mvMin", "100", "peMin", "0", "pePctMax", "20", "sort", "pePct", "desc", "0")},
	{ID: "ma200-up", Label: "大盘股走强", Factor: "momentum",
		Query: q("kind", "stock", "mvMin", "100", "aboveMa200", "1", "sort", "ret20", "desc", "1")},
	{ID: "deep-pb", Label: "股价低于净资产", Factor: "pb",
		Query: q("kind", "stock", "mvMin", "50", "peMin", "0", "pbMin", "0", "pbMax", "0.8", "sort", "pb", "desc", "0")},
	{ID: "etf-mom", Label: "近期最强的 ETF",
		Query: func() url.Values { v := q("kind", "fund", "sort", "ret20", "desc", "1"); v.Del("mvMin"); return v }()},
}

// FindPreset 按 id 查找内置方案。
func FindPreset(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// Filter 返回方案的筛选条件。
func (p Preset) Filter() Filter { return FromQuery(p.Query) }

// Sort 返回排序键与是否降序。
func (p Preset) Sort() (key string, desc bool) {
	return p.Query.Get("sort"), p.Query.Get("desc") != "0"
}

// StockPresetFor 返回筛选条件完全相同的内置股票方案。每套条件只对应一个排序，调用方还须核对排序方向。
func StockPresetFor(f Filter) (Preset, bool) {
	for _, p := range Presets {
		if p.Factor != "" && reflect.DeepEqual(f, p.Filter()) {
			return p, true
		}
	}
	return Preset{}, false
}
