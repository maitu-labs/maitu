package store

import (
	"context"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"
)

// CorpActions 汇总个股的除权事件（stock_bar.mult ≠ 1 的交易日）与现金分红，
// 用于把历史每股现金分红折算到目标日的股本口径（P9-A1/P9-A2）。
//
// stock_bar.mult = 除权日前一日收盘 ÷ 除权参考价。对「10 送 r 派 c」：
// 参考价 = (prevClose - c) / (1 + r)，因此股本扩张倍数 1 + r = mult × (1 - c / prevClose)。
// 除权日之后至目标日的股本扩张倍数之积即为该笔分红的折算分母，避免送转后股息率翻倍。
type CorpActions struct {
	events map[string][]shareEvent
	cash   map[string][]exDividend
	sorted bool
}

type shareEvent struct {
	d         int
	mult      float64
	prevClose float64
}

type exDividend struct {
	ex   int
	cash float64
}

// shareChangeMin 以下的股本扩张视为噪声（纯现金分红的 mult 已按现金扣除，残差应≈1）。
const shareChangeMin = 1.01

func NewCorpActions() *CorpActions {
	return &CorpActions{events: map[string][]shareEvent{}, cash: map[string][]exDividend{}}
}

// AddBar 记录一根日线的除权乘数；mult≈1 的日子不保存。prevClose 为前一交易日不复权收盘价（未知传 0）。
func (c *CorpActions) AddBar(code, date string, mult, prevClose float64) {
	c.addBarInt(code, dateInt(date), mult, prevClose)
}

func (c *CorpActions) addBarInt(code string, d int, mult, prevClose float64) {
	if !(mult > 0) || math.IsInf(mult, 0) || math.Abs(mult-1) < 1e-9 {
		return
	}
	c.events[code] = append(c.events[code], shareEvent{d: d, mult: mult, prevClose: prevClose})
	c.sorted = false
}

// AddDividend 记录一笔每股现金分红（ex 为 YYYY-MM-DD 除权除息日）。
func (c *CorpActions) AddDividend(code, exDate string, cash float64) {
	if !(cash > 0) || math.IsInf(cash, 0) {
		return
	}
	c.cash[code] = append(c.cash[code], exDividend{ex: dateInt(exDate), cash: cash})
	c.sorted = false
}

func (c *CorpActions) ensureSorted() {
	if c.sorted {
		return
	}
	for _, list := range c.events {
		sort.Slice(list, func(i, j int) bool { return list[i].d < list[j].d })
	}
	for _, list := range c.cash {
		sort.Slice(list, func(i, j int) bool { return list[i].ex < list[j].ex })
	}
	c.sorted = true
}

// shareFactor 返回某个除权日的股本扩张倍数（扣除当日现金分红对 mult 的影响）。
func (c *CorpActions) shareFactor(code string, ev shareEvent) float64 {
	cashOn := 0.0
	for _, div := range c.cash[code] {
		if div.ex == ev.d {
			cashOn += div.cash
		}
	}
	f := ev.mult
	if cashOn > 0 && ev.prevClose > cashOn {
		f = ev.mult * (1 - cashOn/ev.prevClose)
	}
	if f < shareChangeMin {
		return 1
	}
	return f
}

// CashTTM 返回 (date-1年, date] 内按目标日股本口径折算后的每股现金分红合计。
// 同一笔分红的下一年同期（除权日相隔 ≥ cashTTMCycleDays 天）也落在窗口里时，只算较新的那笔：
// 除权日每年前后差一两天，按自然年窗口会把一年两次分红的公司（如茅台 2025-12-19、2026-06-26、2026-12-18）
// 在 12 月算成三次，股息率虚高一半。
func (c *CorpActions) CashTTM(code, date string) float64 {
	at, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0
	}
	c.ensureSorted()
	target := dateInt(date)
	start := dateInt(at.AddDate(-1, 0, 0).Format(time.DateOnly))
	var in []exDividend
	for _, div := range c.cash[code] {
		if div.ex > start && div.ex <= target {
			in = append(in, div)
		}
	}
	total := 0.0
	events := c.events[code]
	for i, div := range in {
		if superseded(div, in[i+1:]) {
			continue
		}
		factor := 1.0
		for _, ev := range events {
			if ev.d >= div.ex && ev.d <= target {
				factor *= c.shareFactor(code, ev)
			}
		}
		total += div.cash / factor
	}
	return total
}

// cashTTMCycleDays：两笔分红的除权日相隔这么多天以上，视为同一分红的下一年同期。
const cashTTMCycleDays = 335

// superseded：later（除权日升序）里有没有 div 的下一年同期。
func superseded(div exDividend, later []exDividend) bool {
	from, err := time.Parse("20060102", strconv.Itoa(div.ex))
	if err != nil {
		return false
	}
	for _, next := range later {
		to, err := time.Parse("20060102", strconv.Itoa(next.ex))
		if err == nil && to.Sub(from) >= cashTTMCycleDays*24*time.Hour {
			return true
		}
	}
	return false
}

// loadCorpActions 读取 [fromD, toD] 区间的除权事件与现金分红（仅 mult≠1 的交易日）。
func (s *Store) loadCorpActions(ctx context.Context, fromD, toD int) (*CorpActions, error) {
	out := NewCorpActions()
	lookbackD := fromD
	if t, err := time.Parse(time.DateOnly, intDate(fromD)); err == nil {
		lookbackD = dateInt(t.AddDate(0, 0, -30).Format(time.DateOnly))
	}
	add := func(code string, d int, mult, prev float64) {
		if d >= fromD {
			out.addBarInt(code, d, mult, prev)
		}
	}
	var err error
	if duckDialect() {
		err = s.multEventsSQL(ctx, lookbackD, toD, add)
	} else {
		err = s.sqliteScan().multEvents(ctx, lookbackD, toD, add)
	}
	if err != nil {
		return nil, err
	}
	divs, err := s.duckRead.QueryContext(ctx, `SELECT code, ex_date, cash_per_share FROM stock_cash_dividend WHERE ex_date >= ? AND ex_date <= ?`, intDate(fromD), intDate(toD))
	if err != nil {
		return nil, err
	}
	defer divs.Close()
	for divs.Next() {
		var code, ex string
		var cash float64
		if err := divs.Scan(&code, &ex, &cash); err != nil {
			return nil, err
		}
		out.AddDividend(code, ex, cash)
	}
	return out, divs.Err()
}

// multEventsBatch 是 multEventsSQL 每批的证券数。
const multEventsBatch = 600

// multEventsSQL 用窗口查询按证券分批取全市场的除权日与前收（DuckDB 版的取法；测试里也用来核对逐只取数的结果）。
// DuckDB 做窗口计算要把参与的行都放进内存，memory_limit 又管不住这部分：全市场十几年一次算完，单这一条就要约 1GB，
// 2GB 的容器里会把程序撑到被系统杀掉。窗口本来就按证券分区，分批结果相同，内存降到约 400MB，也不更慢（2026-12-24 实测）。
func (s *Store) multEventsSQL(ctx context.Context, fromD, toD int, add func(code string, d int, mult, prev float64)) error {
	codes, err := s.barCodes(ctx)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(codes, multEventsBatch) {
		if err := s.multEventsBetween(ctx, fromD, toD, batch[0], batch[len(batch)-1], add); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) multEventsBetween(ctx context.Context, fromD, toD int, first, last string, add func(code string, d int, mult, prev float64)) error {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d, mult, COALESCE(prev_close, 0) FROM (
		SELECT code, d, mult, LAG(close) OVER (PARTITION BY code ORDER BY d) AS prev_close
		FROM stock_bar WHERE d >= ? AND d <= ? AND code BETWEEN ? AND ?
	) q WHERE mult > 0 AND ABS(mult - 1) > 1e-9`, fromD, toD, first, last)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var d int
		var mult, prev float64
		if err := rows.Scan(&code, &d, &mult, &prev); err != nil {
			return err
		}
		add(code, d, mult, prev)
	}
	return rows.Err()
}

// barCodes 返回有日线的全部证券代码，从小到大。
func (s *Store) barCodes(ctx context.Context) ([]string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT code FROM stock_bar ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, rows.Err()
}
