// Package screen 定义选股器筛选条件（选股页查询参数、多因子回测 spec.screen 与 MCP 工具共用）。
// 这里只放条件本身与解析 / 校验；按条件过滤 store.ScreenerRow 的实现在 store.ScreenerMatcher，
// 选股页与多因子回测共用同一份过滤逻辑。
package screen

import (
	"errors"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Filter 是选股器筛选条件；JSON 键名与选股页查询参数一致，数值为 nil 表示不限。
type Filter struct {
	Kind     string   `json:"kind,omitempty"` // stock | fund | all（多因子回测只覆盖股票）
	Q        string   `json:"q,omitempty"`    // 代码 / 名称关键字
	PEMin    *float64 `json:"peMin,omitempty"`
	PEMax    *float64 `json:"peMax,omitempty"`
	PBMin    *float64 `json:"pbMin,omitempty"`
	PBMax    *float64 `json:"pbMax,omitempty"`
	PEPctMax *float64 `json:"pePctMax,omitempty"` // 近 5 年 PE 分位上限（0–100）
	PBPctMax *float64 `json:"pbPctMax,omitempty"`
	// PriceMin / PriceMax 是不复权价格（元）：最新截面在盘中用实时价，没有实时价时用最近收盘价；历史截面用当日收盘价。
	PriceMin         *float64 `json:"priceMin,omitempty"`
	PriceMax         *float64 `json:"priceMax,omitempty"`
	ChgMin           *float64 `json:"chgMin,omitempty"` // 当日涨跌幅（%），与价格同一时刻
	ChgMax           *float64 `json:"chgMax,omitempty"`
	TurnoverMin      *float64 `json:"turnoverMin,omitempty"` // 最近交易日换手率（%）
	TurnoverMax      *float64 `json:"turnoverMax,omitempty"`
	MVMin            *float64 `json:"mvMin,omitempty"` // 总市值（亿元）
	MVMax            *float64 `json:"mvMax,omitempty"`
	AmtMin           *float64 `json:"amtMin,omitempty"` // 当日成交额下限（万元）
	AmtMax           *float64 `json:"amtMax,omitempty"`
	Ret20Min         *float64 `json:"ret20Min,omitempty"` // 前 20 日涨跌（%）
	Ret20Max         *float64 `json:"ret20Max,omitempty"`
	ROEMin           *float64 `json:"roeMin,omitempty"`
	DivYieldMin      *float64 `json:"divYieldMin,omitempty"`
	ProfitYoYMin     *float64 `json:"profitYoYMin,omitempty"`
	DebtRatioMax     *float64 `json:"debtRatioMax,omitempty"`
	Vol20Max         *float64 `json:"vol20Max,omitempty"`
	AboveMA200       string   `json:"aboveMa200,omitempty"` // "" | "1" 站上 | "0" 位于下方
	Watched          bool     `json:"watched,omitempty"`    // 仅看自选
	Industry         string   `json:"industry,omitempty"`   // 通达信行业代码或名称
	Board            string   `json:"board,omitempty"`      // 通达信行业 / 概念板块代码或名称
	IndustryPEPctMax *float64 `json:"industryPePctMax,omitempty"`
	Prefix           string   `json:"prefix,omitempty"` // 代码前缀，多个用逗号分隔（如 00 或 000,002）
	// Exclude 是要去掉的行业 / 概念（代码或名称，多个用逗号分隔）：先按其他条件取，再去掉这些；没有行业信息的股票保留。
	Exclude string `json:"exclude,omitempty"`
	Market  string `json:"market,omitempty"` // 上市板块：main 主板 / chinext 创业板 / star 科创板 / bse 北交所，多个用逗号分隔
}

// Market 是一个上市板块的取值与名称。
type Market struct{ Key, Label string }

// Markets 是上市板块的全部取值（与 datasource.ListingBoard 一致）。
var Markets = []Market{{"main", "主板"}, {"chinext", "创业板"}, {"star", "科创板"}, {"bse", "北交所"}}

// MaxExclude 是一次最多排除几个行业或概念。
const MaxExclude = 20

// SplitList 拆开逗号分隔的多个取值（全角逗号、顿号、空白也算分隔）。
func SplitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '，' || r == '、' || unicode.IsSpace(r) })
}

// FromQuery 按选股页查询参数解析条件；无法解析的数值视为不限（与选股页既有行为一致）。
func FromQuery(q url.Values) Filter {
	f := Filter{
		Kind:       q.Get("kind"),
		Q:          strings.TrimSpace(q.Get("q")),
		AboveMA200: q.Get("aboveMa200"),
		Watched:    q.Get("watched") == "1",
		Industry:   strings.TrimSpace(q.Get("industry")),
		Board:      strings.TrimSpace(q.Get("board")),
		Prefix:     strings.TrimSpace(q.Get("prefix")),
		Market:     strings.TrimSpace(q.Get("market")),
		Exclude:    strings.TrimSpace(q.Get("exclude")),
	}
	for key, dst := range f.numbers() {
		*dst = optFloat(q.Get(key))
	}
	return f
}

// numbers 返回各数值条件的查询键与字段地址。
func (f *Filter) numbers() map[string]**float64 {
	return map[string]**float64{
		"peMin": &f.PEMin, "peMax": &f.PEMax, "pbMin": &f.PBMin, "pbMax": &f.PBMax,
		"pePctMax": &f.PEPctMax, "pbPctMax": &f.PBPctMax, "mvMin": &f.MVMin, "mvMax": &f.MVMax,
		"priceMin": &f.PriceMin, "priceMax": &f.PriceMax, "chgMin": &f.ChgMin, "chgMax": &f.ChgMax,
		"turnoverMin": &f.TurnoverMin, "turnoverMax": &f.TurnoverMax,
		"amtMin": &f.AmtMin, "amtMax": &f.AmtMax, "ret20Min": &f.Ret20Min, "ret20Max": &f.Ret20Max,
		"roeMin": &f.ROEMin, "divYieldMin": &f.DivYieldMin, "profitYoYMin": &f.ProfitYoYMin,
		"debtRatioMax": &f.DebtRatioMax, "vol20Max": &f.Vol20Max, "industryPePctMax": &f.IndustryPEPctMax,
	}
}

func optFloat(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &v
}

// Active 报告是否设置了任何筛选条件（证券类别本身不算条件）。
func (f *Filter) Active() bool {
	if f == nil {
		return false
	}
	if f.Q != "" || f.AboveMA200 != "" || f.Watched || f.Industry != "" || f.Board != "" || f.Prefix != "" || f.Market != "" || f.Exclude != "" {
		return true
	}
	for _, p := range f.numbers() {
		if *p != nil {
			return true
		}
	}
	return false
}

// UsesValuationPercentiles 表示依赖个股五年估值分位，不包括行业内排名。
func (f Filter) UsesValuationPercentiles() bool { return f.PEPctMax != nil || f.PBPctMax != nil }

// UsesCurrentState 报告条件是否依赖只有当前值的数据（行业 / 板块成分、自选清单、名称关键字），
// 历史截面上按当前值筛选，存在后视偏差。
func (f *Filter) UsesCurrentState() bool {
	return f != nil && (f.Q != "" || f.Watched || f.Industry != "" || f.Board != "" || f.Exclude != "" || f.IndustryPEPctMax != nil)
}

// Validate 校验取值范围并去掉首尾空白（严格校验，供回测与 MCP 使用；选股页查询参数走宽松的 FromQuery）。
func (f *Filter) Validate() error {
	f.Q, f.Industry, f.Board = strings.TrimSpace(f.Q), strings.TrimSpace(f.Industry), strings.TrimSpace(f.Board)
	switch f.Kind {
	case "", "stock", "fund", "all":
	default:
		return errors.New("筛选条件 kind 须为 stock / fund / all")
	}
	switch f.AboveMA200 {
	case "", "1", "0":
	default:
		return errors.New("筛选条件 aboveMa200 须为 \"1\"（站上）或 \"0\"（位于下方）")
	}
	if utf8.RuneCountInString(f.Q) > 40 || utf8.RuneCountInString(f.Industry) > 64 || utf8.RuneCountInString(f.Board) > 64 {
		return errors.New("筛选条件中的关键字或板块名称过长")
	}
	for key, p := range f.numbers() {
		if *p != nil && (math.IsNaN(**p) || math.IsInf(**p, 0)) {
			return errors.New("筛选条件 " + key + " 须为有限数值")
		}
	}
	return f.Check()
}

// Check 校验代码前缀、上市板块与区间（选股页查询参数也走这一步）：下限高于上限时说清是哪一项，
// 不返回空结果让人以为没有符合条件的股票。
func (f *Filter) Check() error {
	prefixes := SplitList(f.Prefix)
	if len(prefixes) > 10 {
		return errors.New("代码前缀最多 10 个")
	}
	for _, p := range prefixes {
		if len(p) > 6 || strings.Trim(p, "0123456789") != "" {
			return errors.New("代码前缀须为 1–6 位数字，例如 00 或 600")
		}
	}
	excluded := SplitList(f.Exclude)
	if len(excluded) > MaxExclude {
		return errors.New("排除的行业或概念最多 " + strconv.Itoa(MaxExclude) + " 个")
	}
	for _, name := range excluded {
		if utf8.RuneCountInString(name) > 30 {
			return errors.New("排除的行业或概念名称过长")
		}
	}
	for _, key := range SplitList(f.Market) {
		if !slices.ContainsFunc(Markets, func(m Market) bool { return m.Key == key }) {
			return errors.New("上市板块只支持 main 主板、chinext 创业板、star 科创板、bse 北交所")
		}
	}
	for _, r := range []struct {
		label  string
		lo, hi *float64
	}{
		{"价格", f.PriceMin, f.PriceMax}, {"涨跌幅", f.ChgMin, f.ChgMax}, {"换手率", f.TurnoverMin, f.TurnoverMax},
		{"成交额", f.AmtMin, f.AmtMax}, {"总市值", f.MVMin, f.MVMax}, {"PE", f.PEMin, f.PEMax}, {"PB", f.PBMin, f.PBMax},
		{"近 20 日涨跌", f.Ret20Min, f.Ret20Max},
	} {
		if r.lo != nil && r.hi != nil && *r.lo > *r.hi {
			num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
			return errors.New(r.label + "下限 " + num(*r.lo) + " 高于上限 " + num(*r.hi) + "，请改正后再筛")
		}
	}
	return nil
}
