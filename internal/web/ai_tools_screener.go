package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// query_screener 的后端：与选股页同一次筛选（runScreen），结果按行装进单工具的字节上限——
// 装不下时少给几行并写明“共 N 只，已给 M 只”和下一页的 offset，不让注册表把 JSON 截成半截。

const (
	// aiScreenBudget 给行数据与说明留的字节数（注册表上限 tools.MaxOutputBytes，再长会被截断）。
	aiScreenBudget = tools.MaxOutputBytes - 256
	aiScreenKeep   = 10 * time.Minute
	aiScreenMax    = 4
)

// aiScreenPages 保存最近几次查询的完整排序结果：盘中价格每分钟在变，翻页沿用第一页那一刻的名单，不重不漏。
type aiScreenPages struct {
	mu    sync.Mutex
	items map[string]aiScreenPage
}

type aiScreenPage struct {
	at  time.Time
	res *screenResult
}

func (p *aiScreenPages) get(key string, now time.Time) *screenResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if it, ok := p.items[key]; ok && now.Sub(it.at) < aiScreenKeep {
		return it.res
	}
	return nil
}

func (p *aiScreenPages) put(key string, res *screenResult, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = map[string]aiScreenPage{}
	}
	kept := *res // 只留名单和只数，不留整份全市场行
	kept.Rows, kept.Matched = nil, slices.Clip(slices.Clone(res.Matched))
	p.items[key] = aiScreenPage{at: now, res: &kept}
	for len(p.items) > aiScreenMax {
		oldest := ""
		for k, it := range p.items {
			if oldest == "" || it.at.Before(p.items[oldest].at) {
				oldest = k
			}
		}
		delete(p.items, oldest)
	}
}

// aiScreenColumn 是结果表的一列；keys 是用到它的条件键与排序键，空表示总是给。
type aiScreenColumn struct {
	label string
	keys  []string
	value func(store.ScreenerRow) any
}

func numCell(v *float64, scale float64, digits int) any {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	p := math.Pow10(digits)
	return math.Round(*v*scale*p) / p
}

func numColumn(label string, get func(store.ScreenerRow) *float64, scale float64, digits int, keys ...string) aiScreenColumn {
	return aiScreenColumn{label: label, keys: keys, value: func(r store.ScreenerRow) any { return numCell(get(r), scale, digits) }}
}

var aiScreenColumns = []aiScreenColumn{
	{label: "代码", value: func(r store.ScreenerRow) any { return r.Code }},
	{label: "名称", value: func(r store.ScreenerRow) any { return r.Name }},
	{label: "价格(元)", value: func(r store.ScreenerRow) any { return round4(r.EffectivePrice()) }},
	numColumn("涨跌幅(%)", func(r store.ScreenerRow) *float64 { return r.Ret1 }, 100, 2),
	numColumn("总市值(亿)", func(r store.ScreenerRow) *float64 { return r.TotalMV }, 1, 1),
	numColumn("PE(TTM)", func(r store.ScreenerRow) *float64 { return r.PETTM }, 1, 1),
	numColumn("换手率(%)", func(r store.ScreenerRow) *float64 { return r.Turnover }, 1, 2, "turnover"),
	numColumn("成交额(万)", func(r store.ScreenerRow) *float64 { return r.Amount }, 1, 0, "amt", "amount"),
	numColumn("PB", func(r store.ScreenerRow) *float64 { return r.PB }, 1, 2, "pb"),
	numColumn("5年PE分位", func(r store.ScreenerRow) *float64 { return r.PEPct5Y }, 1, 0, "pePct"),
	numColumn("5年PB分位", func(r store.ScreenerRow) *float64 { return r.PBPct5Y }, 1, 0, "pbPct"),
	numColumn("行业内PE分位", func(r store.ScreenerRow) *float64 { return r.IndustryPEPct }, 1, 0, "industryPePct"),
	numColumn("行业内PB分位", func(r store.ScreenerRow) *float64 { return r.IndustryPBPct }, 1, 0, "industryPbPct"),
	numColumn("ROE(%)", func(r store.ScreenerRow) *float64 { return r.ROE }, 1, 1, "roe"),
	numColumn("股息率(%)", func(r store.ScreenerRow) *float64 { return r.DivYieldTTM }, 1, 2, "divYield", "divYieldTtm"),
	numColumn("净利润同比(%)", func(r store.ScreenerRow) *float64 { return r.ProfitYoY }, 1, 1, "profitYoY"),
	numColumn("负债率(%)", func(r store.ScreenerRow) *float64 { return r.DebtRatio }, 1, 1, "debtRatio"),
	numColumn("20日年化波动(%)", func(r store.ScreenerRow) *float64 { return r.Vol20 }, 1, 1, "vol20"),
	numColumn("近20日(%)", func(r store.ScreenerRow) *float64 { return r.Ret20 }, 100, 1, "ret20"),
	numColumn("近60日(%)", func(r store.ScreenerRow) *float64 { return r.Ret60 }, 100, 1, "ret60"),
	numColumn("相对MA200(%)", func(r store.ScreenerRow) *float64 { return r.DistMA200 }, 100, 1, "distMa200", "aboveMa200"),
	{label: "行业", keys: []string{"industry", "board", "exclude"}, value: func(r store.ScreenerRow) any { return r.Industry }},
}

// aiScreenResult 的字段顺序就是给模型看的顺序：先写共几只、给了几只，再给名单。
type aiScreenResult struct {
	Summary    string   `json:"summary"`
	Total      int      `json:"total"`
	Returned   int      `json:"returned"`
	Offset     int      `json:"offset"`
	NextOffset int      `json:"nextOffset,omitempty"`
	PriceBasis string   `json:"priceBasis"`
	PriceTime  string   `json:"priceTime"`
	NoTrade    int      `json:"noTradeCount"`
	Universe   int      `json:"universe"`
	Notes      []string `json:"notes,omitempty"`
	Columns    []string `json:"columns"`
	Rows       [][]any  `json:"rows"`
}

func screenSummary(total, offset, returned int) string {
	switch {
	case total == 0:
		return "共 0 只，没有符合条件的证券"
	case returned == 0:
		return fmt.Sprintf("共 %d 只，已给 0 只：offset=%d 已超出范围", total, offset)
	case offset == 0 && returned == total:
		return fmt.Sprintf("共 %d 只，已给 %d 只，已列全", total, returned)
	}
	text := fmt.Sprintf("共 %d 只，已给 %d 只（第 %d–%d 只）", total, returned, offset+1, offset+returned)
	if next := offset + returned; next < total {
		return text + fmt.Sprintf("，没有列全：还有 %d 只，条件不变、offset=%d 继续取", total-next, next)
	}
	return text + "，已到最后一只"
}

func pricingText(p screenPricing) string {
	if p.Basis != "live" {
		return "价格是 " + p.At + " 的收盘价（不复权），不是盘中现价"
	}
	what := "盘中实时价"
	if len(p.At) >= 16 && p.At[11:16] >= "15:00" {
		what = "当天收盘后的报价"
	}
	return fmt.Sprintf("价格与涨跌幅是%s（不复权，行情时间 %s），其余指标按 %s 收盘", what, p.At, p.Section)
}

func (b aiToolBackend) QueryScreener(ctx context.Context, q tools.ScreenerQuery) (any, error) {
	s := b.s
	filter := q.Filter()
	cond := q
	cond.Offset, cond.Limit = 0, 0
	raw, _ := json.Marshal(cond)
	key, now := string(raw), s.now()
	// 用到近 5 年分位的筛选或排序、而长历史还没就绪：在读翻页缓存之前就拒绝，原话告诉用户在补历史。
	// 照常筛会得到“共 0 只，没有符合条件的证券”，那不是事实。
	if err := s.store.CheckScreenerHistory(ctx, filter, q.Sort); store.IsHistoryPending(err) {
		return nil, &tools.UserError{Msg: "现在回答不了：条件或排序用到了近 5 年估值分位。" + err.Error() + "。这不代表没有符合条件的证券；可以先去掉分位条件，按市值、市盈率、涨跌幅等近期指标筛"}
	}
	var res *screenResult
	recomputed := false
	if q.Offset > 0 {
		res = s.aiScreens.get(key, now)
	}
	if res == nil {
		recomputed = q.Offset > 0
		var err error
		if res, err = s.runScreen(ctx, filter, "", false); err != nil {
			var notFound *store.BoardNotFoundError
			var unknown *store.ExcludeNotFoundError
			if errors.As(err, &notFound) || errors.As(err, &unknown) {
				return nil, &tools.UserError{Msg: err.Error()}
			}
			return nil, err
		}
		sortKey := q.Sort
		if sortKey == "" {
			sortKey = "mv"
		}
		store.SortScreenerRows(res.Matched, sortKey, !q.Asc)
		s.aiScreens.put(key, res, now)
	}
	from := min(q.Offset, len(res.Matched))
	page := slices.Clone(res.Matched[from:min(from+q.Limit, len(res.Matched))])
	fillScreenerNames(ctx, s, page)
	var notes []string
	if recomputed {
		notes = append(notes, "前面几页的名单已过期，这一页按最新价格重新筛过，可能与前面重复或漏掉；要完整名单请从 offset=0 重新取")
	}
	return buildAIScreenResult(res, page, q, filter, notes), nil
}

func buildAIScreenResult(res *screenResult, page []store.ScreenerRow, q tools.ScreenerQuery, filter screen.Filter, notes []string) aiScreenResult {
	used := map[string]bool{q.Sort: true}
	rawFilter, _ := json.Marshal(filter)
	var set map[string]any
	_ = json.Unmarshal(rawFilter, &set)
	for k := range set {
		used[strings.TrimSuffix(strings.TrimSuffix(k, "Min"), "Max")] = true
	}
	var cols []aiScreenColumn
	for _, c := range aiScreenColumns {
		if len(c.keys) == 0 || slices.ContainsFunc(c.keys, func(k string) bool { return used[k] }) {
			cols = append(cols, c)
		}
	}
	// 停牌、当天没有成交，或只有收盘价的行（盘中筛基金）单独写明价格是哪天的。
	mainAt := res.Pricing.At
	remark := func(r store.ScreenerRow) any {
		switch {
		case r.NoTrade:
			return "停牌或当天无成交，价格是 " + r.PriceAt + " 收盘价"
		case r.PriceAt != mainAt && len(r.PriceAt) > len(time.DateOnly):
			return "当天日线还没入库，价格是 " + r.PriceAt + " 的报价"
		case r.PriceAt != mainAt:
			return "价格是 " + r.PriceAt + " 收盘价"
		}
		return nil
	}
	if slices.ContainsFunc(page, func(r store.ScreenerRow) bool { return remark(r) != nil }) {
		cols = append(cols, aiScreenColumn{label: "备注", value: remark})
	}
	total := len(res.Matched)
	out := aiScreenResult{Total: total, Offset: q.Offset, PriceBasis: pricingText(res.Pricing), PriceTime: res.Pricing.At,
		NoTrade: res.Pricing.NoTrade, Universe: res.Universe, Notes: notes, Rows: [][]any{}}
	if len(res.Excluded) > 0 {
		names := make([]string, len(res.Excluded))
		for i, b := range res.Excluded {
			names[i] = b.Name
		}
		note := "已排除：" + strings.Join(names, "、")
		if res.NoIndustry > 0 {
			note += fmt.Sprintf("；有 %d 只没有行业信息，已保留", res.NoIndustry)
		}
		out.Notes = append(out.Notes, note)
	}
	for _, label := range res.NoData {
		out.Notes = append(out.Notes, "本地没有"+label+"股票的日线，这个板块筛不了，0 只不代表没有")
	}
	for _, c := range cols {
		label := c.label
		// 价格是今天的，成交额、换手率还是上一个截面日的：列名写明日期，不让人当成今天的。
		if res.Pricing.Basis == "live" && len(res.Pricing.Section) == 10 && (strings.HasPrefix(label, "成交额") || strings.HasPrefix(label, "换手率")) {
			label += " " + res.Pricing.Section[5:]
		}
		out.Columns = append(out.Columns, label)
	}
	// 先按最长的说明算固定部分，再逐行累计，装不下就停。
	out.Summary, out.NextOffset, out.Returned = screenSummary(total, q.Offset, max(0, len(page)-1)), total, len(page)
	size := jsonLen(out)
	for _, r := range page {
		row := make([]any, len(cols))
		for i, c := range cols {
			row[i] = c.value(r)
		}
		n := jsonLen(row) + 1
		if size+n > aiScreenBudget && len(out.Rows) > 0 {
			break
		}
		size += n
		out.Rows = append(out.Rows, row)
	}
	out.Returned, out.NextOffset = len(out.Rows), 0
	if next := q.Offset + out.Returned; out.Returned > 0 && next < total {
		out.NextOffset = next
	}
	out.Summary = screenSummary(total, q.Offset, out.Returned)
	return out
}

func jsonLen(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}
