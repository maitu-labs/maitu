package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"market-thermometer/internal/screen"
)

// 带筛选条件的回测原来每个调仓月各建一份全市场选股截面，相邻两份读的大多是同一批行。
// 这里按证券把整段日线、估值和成交只读一遍，在内存里逐个调仓日取出那天该看到的行，一次产出全部截面。
//
// 逐列的计算和单日截面（buildScreenerSnapshot）是同一段代码：screenerBaseRow、screenerExt.fill、CashTTM、fundamentalAt。
// 两边不同的只有“取哪些行”：那边写在 SQL 里，这边是 screenSeries 的几个方法。TestScreenerPanelMatchesSnapshot 逐列比对两边，
// 改了任何一边的取数口径都要一起改。

// screenNeed 是筛选条件用到、又要多读很多行的数据；没用到就不读，对应的列留空。
type screenNeed struct {
	pct bool // 近 5 年 PE / PB 分位
	div bool // 股息率
}

func screenNeedOf(filters []screen.Filter) (need screenNeed) {
	for _, f := range filters {
		need.pct = need.pct || f.PEPctMax != nil || f.PBPctMax != nil
		need.div = need.div || f.DivYieldMin != nil
	}
	return need
}

// screenExtDay 是一天的估值与成交。
type screenExtDay struct {
	d                                        int
	pe, pb, totalMV, floatMV, amount, volume sql.NullFloat64
}

// screenSeries 是一只证券覆盖全部截面日的日线和扩展行，都按日期升序；ratios 只有日期、PE、PB，是 exts 之前更早的那段。
type screenSeries struct {
	bars         []screenerBar
	exts, ratios []screenExtDay
}

func upTo[T any](list []T, d int, day func(T) int) int {
	return sort.Search(len(list), func(i int) bool { return day(list[i]) > d })
}

func barDay(b screenerBar) int  { return b.d }
func extDay(e screenExtDay) int { return e.d }

// barsAt 对应 screenerBars：[asOf-20000, asOf] 内最近 205 根。
func (x *screenSeries) barsAt(asOf int) []screenerBar {
	hi := upTo(x.bars, asOf, barDay)
	return x.bars[max(hi-205, upTo(x.bars, asOf-20001, barDay)):hi]
}

// latest 对应 screenerExts 里最近一次估值、最近一次成交。
func (x *screenSeries) latest(asOf int) (e screenerExt) {
	for i := upTo(x.exts, asOf, extDay) - 1; i >= 0 && x.exts[i].d >= asOf-20000 && (!e.valD.Valid || !e.amtD.Valid); i-- {
		r := x.exts[i]
		if !e.valD.Valid && (r.pe.Valid || r.pb.Valid || r.totalMV.Valid) {
			e.valD = sql.NullInt64{Int64: int64(r.d), Valid: true}
			e.pe, e.pb, e.totalMV, e.floatMV = r.pe, r.pb, r.totalMV, r.floatMV
		}
		if !e.amtD.Valid && r.amount.Float64 > 0 {
			e.amtD = sql.NullInt64{Int64: int64(r.d), Valid: true}
			e.amount, e.volume = r.amount, r.volume
		}
	}
	return e
}

// ratiosFrom 是 asOf 那天算近 5 年分位要用到的最早一天。
func (e screenerExt) ratiosFrom(asOf int) int { return max(asOf-70000, int(e.valD.Int64)-50000) }

// count 对应 screenerExts 里近 5 年 PE / PB 分位的计数。
func (x *screenSeries) count(e *screenerExt, asOf int) {
	from, to := e.ratiosFrom(asOf), int(e.valD.Int64)
	for _, list := range [2][]screenExtDay{x.ratios, x.exts} {
		for _, r := range list[upTo(list, from-1, extDay):upTo(list, to, extDay)] {
			if r.pe.Float64 > 0 {
				e.peN++
				if e.pe.Float64 > 0 && r.pe.Float64 <= e.pe.Float64 {
					e.peLE++
				}
			}
			if r.pb.Float64 > 0 {
				e.pbN++
				if e.pb.Float64 > 0 && r.pb.Float64 <= e.pb.Float64 {
					e.pbLE++
				}
			}
		}
	}
}

// cashAt 对应 loadCorpActions(asOf 前一年, asOf) 之后的 CashTTM：除权日的前收只在往前多看 30 天的范围里找。
func (x *screenSeries) cashAt(code, asOf string, asOfInt int, dividends []exDividend) float64 {
	if len(dividends) == 0 {
		return 0
	}
	from := oneYearBefore(asOf)
	at, _ := time.Parse(time.DateOnly, from)
	lookback, fromD := dateInt(at.AddDate(0, 0, -30).Format(time.DateOnly)), dateInt(from)
	c := NewCorpActions()
	c.cash[code] = dividends
	for i := upTo(x.bars, fromD-1, barDay); i < len(x.bars) && x.bars[i].d <= asOfInt; i++ {
		prev := 0.0
		if i > 0 && x.bars[i-1].d >= lookback {
			prev = x.bars[i-1].c
		}
		c.addBarInt(code, x.bars[i].d, x.bars[i].m, prev)
	}
	return c.CashTTM(code, asOf)
}

// screenPanel 是一次多期取数的参数和结果。
type screenPanel struct {
	m     *MultiFactorSource
	need  screenNeed
	codes []string // 股票，升序
	dates []int    // 截面日，升序
	funds map[string][]fundRow

	out  [][]ScreenerRow // out[k][i]：第 k 个截面日、第 i 只；没进截面的 Code 为空
	seen []atomic.Bool   // 第 k 个截面日当天有没有股票日线
}

// screenSections 一次产出多个截面日的全市场股票截面（代码升序），内容同 buildScreenerSnapshot 里的股票行，need 没要的列留空。
// 当天没有股票日线的截面日（单日截面会退到更早的一天）返回 nil，由调用方照单日的办法取。m 须已 init。
func (m *MultiFactorSource) screenSections(ctx context.Context, dates []int, need screenNeed) ([][]ScreenerRow, error) {
	return m.runScreenPanel(ctx, dates, need, func(p *screenPanel) error {
		if duckDialect() {
			return p.readDuck(ctx, m.s.duckRead)
		}
		return p.readSQLite(ctx, m.s.sqliteScan())
	})
}

func (m *MultiFactorSource) runScreenPanel(ctx context.Context, dates []int, need screenNeed, read func(*screenPanel) error) ([][]ScreenerRow, error) {
	funds, err := m.fundamentalTable(ctx)
	if err != nil {
		return nil, err
	}
	m.action.ensureSorted()
	p := &screenPanel{m: m, need: need, codes: slices.Sorted(maps.Keys(m.meta)), dates: dates, funds: funds,
		out: make([][]ScreenerRow, len(dates)), seen: make([]atomic.Bool, len(dates))}
	for k := range p.out {
		p.out[k] = make([]ScreenerRow, len(p.codes))
	}
	if err := read(p); err != nil {
		return nil, err
	}
	for k := range p.out {
		if !p.seen[k].Load() {
			p.out[k] = nil
			continue
		}
		p.out[k] = slices.DeleteFunc(p.out[k], func(r ScreenerRow) bool { return r.Code == "" })
	}
	return p.out, nil
}

// ratiosFrom 返回 x 算分位还要往前读到哪一天；0 表示不用再读。
func (p *screenPanel) ratiosFrom(x *screenSeries) int {
	if !p.need.pct {
		return 0
	}
	from := 0
	for _, d := range p.dates {
		if e := x.latest(d); e.pe.Float64 > 0 || e.pb.Float64 > 0 {
			if f := e.ratiosFrom(d); from == 0 || f < from {
				from = f
			}
		}
	}
	return from
}

// fill 算出第 i 只证券在全部截面日的行。
func (p *screenPanel) fill(i int, x *screenSeries) {
	code := p.codes[i]
	for k, d := range p.dates {
		buf := x.barsAt(d)
		if len(buf) > 0 && buf[len(buf)-1].d == d {
			p.seen[k].Store(true)
		}
		asOf := intDate(d)
		at, _ := time.Parse(time.DateOnly, asOf)
		row, ok := screenerBaseRow(code, SecStock, p.m.meta[code].name, buf, at)
		if !ok {
			continue
		}
		if f, ok := fundamentalAt(code, p.funds[code], asOf); ok {
			row.ROE, row.ProfitYoY, row.DebtRatio, row.DivYieldTTM = f.ROE, f.ProfitYoY, f.DebtRatio, f.DivYieldTTM
		}
		if p.need.div {
			if cash := x.cashAt(code, asOf, d, p.m.action.cash[code]); cash > 0 && row.Close > 0 {
				row.DivYieldTTM = new(round4(100 * cash / row.Close))
			}
		} else {
			row.DivYieldTTM = nil
		}
		e := x.latest(d)
		if p.need.pct {
			x.count(&e, d)
		}
		e.fill(&row, buf, d)
		p.out[k][i] = row
	}
}

// screenPlanned 用 filters（keys 是各自的键）筛 date 那天的截面；计划里 date 之后的决策日一起算好，留给后面几期取
// （m.screened）。不在计划里的日子只算这一天。返回这次算出的全部结果。
func (m *MultiFactorSource) screenPlanned(ctx context.Context, date string, filters []screen.Filter, keys []string) (map[screenStep][]string, error) {
	matchers := make([]*ScreenerMatcher, len(filters))
	for i, f := range filters {
		watched, err := m.watched(ctx, f)
		if err != nil {
			return nil, err
		}
		if matchers[i], err = m.s.NewScreenerMatcher(ctx, f, watched); err != nil {
			return nil, err
		}
	}
	d := dateInt(date)
	dates := []int{d}
	m.panelMu.Lock()
	if i, ok := slices.BinarySearch(m.plan, d); ok {
		dates = m.plan[i:min(i+mfPanelDates, len(m.plan))]
	}
	m.panelMu.Unlock()
	need := screenNeedOf(filters)
	sections := make([][]ScreenerRow, len(dates))
	if full, err := m.s.marketCutoff(ctx, dates[len(dates)-1]); err != nil {
		return nil, err
	} else if len(dates) > 1 && full == dates[len(dates)-1] { // 全市场日线还没到计划里的最后一天时，照单日的办法逐日取
		if sections, err = m.screenSections(ctx, dates, need); err != nil {
			return nil, err
		}
	}
	out := map[screenStep][]string{}
	for k, d := range dates {
		rows, day := sections[k], intDate(d)
		sections[k] = nil
		if rows == nil {
			if k > 0 {
				continue // 轮到那一天再单独取
			}
			var asOf string
			var err error
			if rows, asOf, err = m.s.buildScreenerSnapshot(ctx, day, need.pct); err != nil {
				return nil, err
			}
			if asOf > day {
				return nil, errors.New("选股截面晚于决策日")
			}
		}
		for i, matcher := range matchers {
			matched, _ := matcher.Apply(rows, m.primary)
			out[screenStep{day, keys[i]}] = orderedCodes(matched, filters[i])
		}
	}
	m.panelMu.Lock()
	defer m.panelMu.Unlock()
	if m.screened == nil {
		m.screened = map[screenStep][]string{}
	}
	maps.Copy(m.screened, out)
	return out, nil
}

// watched 返回筛选条件要用的自选名单；没用到时为 nil。
func (m *MultiFactorSource) watched(ctx context.Context, f screen.Filter) (map[string]bool, error) {
	if !f.Watched {
		return nil, nil
	}
	list, err := m.s.StockWatched(ctx)
	if err != nil {
		return nil, err
	}
	watched := make(map[string]bool, len(list))
	for _, w := range list {
		watched[w.Kind+":"+w.Code] = true
	}
	return watched, nil
}

const screenExtCols = `d, pe_ttm, pb, total_mv, float_mv, amount, volume`

// readSQLite 逐只证券取数（普通版）。
func (p *screenPanel) readSQLite(ctx context.Context, scan *sqliteScan) error {
	from, to := p.dates[0]-20000, p.dates[len(p.dates)-1]
	return scan.each(ctx, p.codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d, close, mult FROM stock_bar WHERE code=? AND d>=? AND d<=? ORDER BY d`,
			`SELECT `+screenExtCols+` FROM stock_daily_ext WHERE code=? AND d>=? AND d<=? ORDER BY d`,
			`SELECT d, pe_ttm, pb FROM stock_daily_ext WHERE code=? AND d>=? AND d<? AND (pe_ttm>0 OR pb>0) ORDER BY d`)
		if err != nil {
			return nil, err
		}
		var x screenSeries
		return func(i int, code string) error {
			x.bars, x.exts, x.ratios = x.bars[:0], x.exts[:0], x.ratios[:0]
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var b screenerBar
				err := r.Scan(&b.d, &b.c, &b.m)
				x.bars = append(x.bars, b)
				return err
			}, code, from, to); err != nil || len(x.bars) == 0 {
				return err // 整段都没有日线：哪一期都不进截面
			}
			if err := queryEach(ctx, st[1], func(r *sql.Rows) error {
				var e screenExtDay
				err := r.Scan(&e.d, &e.pe, &e.pb, &e.totalMV, &e.floatMV, &e.amount, &e.volume)
				x.exts = append(x.exts, e)
				return err
			}, code, from, to); err != nil {
				return err
			}
			if older := p.ratiosFrom(&x); older > 0 && older < from {
				if err := queryEach(ctx, st[2], func(r *sql.Rows) error {
					var e screenExtDay
					err := r.Scan(&e.d, &e.pe, &e.pb)
					x.ratios = append(x.ratios, e)
					return err
				}, code, older, from); err != nil {
					return err
				}
			}
			p.fill(i, &x)
			return nil
		}, nil
	})
}

// readDuck 按证券分批取数（DuckDB 版），每只的行拼成列表一次取回，办法同 crossBlockSQL。
func (p *screenPanel) readDuck(ctx context.Context, db *sql.DB) error {
	from, to := p.dates[0]-20000, p.dates[len(p.dates)-1]
	at := 0
	for batch := range slices.Chunk(p.codes, mfPanelBatch(from, to)) {
		series := make([]screenSeries, len(batch))
		load := func(cols, table string, from, to int, add func(x *screenSeries, cols [][]any, k, d int) bool) error {
			args := []any{from, to, batch[0], batch[len(batch)-1]}
			for _, code := range batch {
				args = append(args, code)
			}
			return loadLists(ctx, db, batch, `SELECT code, list(`+strings.ReplaceAll(cols, ", ", "), list(")+`) FROM `+table+
				` WHERE d >= ? AND d <= ? AND code >= ? AND code <= ? AND code IN (`+strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")+`) GROUP BY code`,
				args, strings.Count(cols, ",")+1, func(i int, cols [][]any) error {
					for k := range cols[0] {
						if d, ok := listInt(cols[0][k]); !ok || !add(&series[i], cols, k, d) {
							return errPanelValue
						}
					}
					return nil
				})
		}
		ext := func(dst *[]screenExtDay, cols [][]any, k, d int) bool {
			e, ok := screenExtDay{d: d}, true
			for c, v := range []*sql.NullFloat64{&e.pe, &e.pb, &e.totalMV, &e.floatMV, &e.amount, &e.volume}[:len(cols)-1] {
				ok = ok && listFloat(cols[c+1][k], v)
			}
			*dst = append(*dst, e)
			return ok
		}
		if err := load(`d, close, mult`, `stock_bar`, from, to, func(x *screenSeries, cols [][]any, k, d int) bool {
			c, okC := cols[1][k].(float64)
			m, okM := cols[2][k].(float64)
			x.bars = append(x.bars, screenerBar{d: d, c: c, m: m})
			return okC && okM
		}); err != nil {
			return err
		}
		if err := load(screenExtCols, `stock_daily_ext`, from, to, func(x *screenSeries, cols [][]any, k, d int) bool {
			return ext(&x.exts, cols, k, d)
		}); err != nil {
			return err
		}
		older := 0
		for i := range series {
			x := &series[i]
			slices.SortFunc(x.bars, func(a, b screenerBar) int { return a.d - b.d })
			slices.SortFunc(x.exts, func(a, b screenExtDay) int { return a.d - b.d })
			if f := p.ratiosFrom(x); f > 0 && f < from && (older == 0 || f < older) {
				older = f
			}
		}
		if older > 0 {
			if err := load(`d, pe_ttm, pb`, `stock_daily_ext`, older, from-1, func(x *screenSeries, cols [][]any, k, d int) bool {
				return ext(&x.ratios, cols, k, d)
			}); err != nil {
				return err
			}
		}
		for i := range series {
			slices.SortFunc(series[i].ratios, func(a, b screenExtDay) int { return a.d - b.d })
			p.fill(at+i, &series[i])
		}
		at += len(batch)
	}
	return nil
}
