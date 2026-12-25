package tdx

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"

	ds "market-thermometer/internal/datasource"
)

// seamSeries 造一只证券的全部日线（从 2019-01-02 起的工作日）：skip 里的日期没有日线（长停牌），
// halted 里的日期有日线但没有成交（个别主站停牌日也回一根）。价格每天变一点，除权后的乘数才不会碰巧相等。
func seamSeries(days int, skip, halted map[string]bool) []proto.SecurityBar {
	var out []proto.SecurityBar
	d := time.Date(2019, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := 0; len(out) < days; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		i++
		day := d.Format(time.DateOnly)
		if skip[day] {
			continue
		}
		b := bar(day, 10+float64(i%37)*0.13, 1000)
		if halted[day] {
			b.Vol, b.Amount = 0, 0
		}
		out = append(out, b)
	}
	return out
}

// seamPager 按通达信的方式翻页：start 从最新一根往前数，每页 pageSize 根，页内按日期升序。
func seamPager(series []proto.SecurityBar, calls *int) func(uint16) ([]proto.SecurityBar, error) {
	return func(start uint16) ([]proto.SecurityBar, error) {
		*calls++
		hi := len(series) - int(start)
		if hi <= 0 {
			return nil, nil
		}
		return slices.Clone(series[max(0, hi-pageSize):hi]), nil
	}
}

// seamBars 走一遍 Bars 的取数路径：翻页到 from 之前、套除权事件、再裁到 from 以后。
func seamBars(t *testing.T, series []proto.SecurityBar, evs []event, from string) ([]ds.StockBar, int) {
	t.Helper()
	calls := 0
	raw, err := pageDaily(context.Background(), from, seamPager(series, &calls))
	if err != nil {
		t.Fatal(err)
	}
	all, ext := build(raw, slices.Clone(evs))
	bars, _ := window(all, ext, from, "9999-12-31", "9999-12-31")
	return bars, calls
}

// 首次初始化分两遍取日线：第一遍只取最近一段，取到的每一行（日期、收盘、除权乘数）都要和从头取全的相同，
// 这样前复权价在两遍之间、两遍之后都是同一条线。接缝落在除权日、停牌、页边界上都要成立。
func TestRecentWindowMatchesFullHistory(t *testing.T) {
	const days = 1500
	plain := seamSeries(days, nil, nil)
	date := func(series []proto.SecurityBar, fromEnd int) string { return dateOf(series[len(series)-1-fromEnd]) }

	// 长停牌：倒数第 300–360 根的日期整段没有日线；停牌期间还有一次除权。
	skip := map[string]bool{}
	for i := 300; i <= 360; i++ {
		skip[date(plain, i)] = true
	}
	suspended := seamSeries(days, skip, nil)
	// 停牌日也回日线、但没有成交：接缝前连着 30 根都是这样的。
	halted := map[string]bool{}
	for i := 300; i < 330; i++ {
		halted[date(plain, i)] = true
	}
	zeroVol := seamSeries(days, nil, halted)

	cases := []struct {
		name   string
		series []proto.SecurityBar
		evs    []event
		from   string
		pages  int // 第一遍应该只翻这么多页；0 表示不检查
	}{
		{"普通：一页以内", plain, []event{{date: date(plain, 100), fenhong: 3}}, date(plain, 380), 1},
		{"除权日正好是接缝后的第一根", plain, []event{{date: date(plain, 380), fenhong: 5, songzhuan: 10}}, date(plain, 380), 1},
		{"除权日是接缝前的最后一根", plain, []event{{date: date(plain, 381), songzhuan: 5}}, date(plain, 380), 1},
		{"起点落在非交易日", plain, []event{{date: date(plain, 380), fenhong: 2}}, func() string {
			d, _ := time.Parse(time.DateOnly, date(plain, 380))
			for d = d.AddDate(0, 0, -1); d.Weekday() != time.Sunday; d = d.AddDate(0, 0, -1) {
			}
			return d.Format(time.DateOnly)
		}(), 1},
		{"接缝正好在页边界：第一页最老的一根就是起点", plain, []event{{date: date(plain, 399), fenhong: 4}}, date(plain, 399), 2},
		{"长停牌跨过接缝，停牌期间除权", suspended, []event{{date: date(plain, 330), songzhuan: 10}}, date(plain, 340), 1},
		{"接缝前连着 30 根没有成交，期间除权", zeroVol, []event{{date: date(plain, 310), fenhong: 6, songzhuan: 3}}, date(plain, 299), 1},
		{"接缝前整页都没有成交：再往前翻一页", func() []proto.SecurityBar {
			h := map[string]bool{}
			for i := 300; i < 420; i++ {
				h[date(plain, i)] = true
			}
			return seamSeries(days, nil, h)
		}(), []event{{date: date(plain, 350), songzhuan: 10}}, date(plain, 299), 2},
		{"上市不足一页", seamSeries(120, nil, nil), []event{{date: dateOf(seamSeries(120, nil, nil)[60]), fenhong: 1}}, "2010-01-01", 1},
		{"扩缩股（ETF 拆分）在接缝", plain, []event{{date: date(plain, 380), suogu: 2}}, date(plain, 380), 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			full, _ := seamBars(t, c.series, c.evs, "1990-01-01")
			recent, pages := seamBars(t, c.series, c.evs, c.from)
			if c.pages > 0 && pages != c.pages {
				t.Fatalf("第一遍翻了 %d 页，应为 %d 页", pages, c.pages)
			}
			var want []ds.StockBar
			for _, b := range full {
				if b.Date >= c.from {
					want = append(want, b)
				}
			}
			if len(recent) == 0 || !slices.Equal(recent, want) {
				t.Fatalf("最近一段 %d 行，从头取全后同一段 %d 行；首行 %+v / %+v", len(recent), len(want), first(recent), first(want))
			}
			// 两遍之间多了一个交易日：第二遍从头取全后覆盖，结果就是从头取一遍的结果。
			next := append(slices.Clone(c.series), bar("2030-01-02", 11, 1000))
			again, _ := seamBars(t, next, c.evs, "1990-01-01")
			if !slices.Equal(again[:len(full)], full) {
				t.Fatal("多一个交易日后，之前的日线变了")
			}
			// 有除权的用例：乘数不能全是 1，否则这条用例什么也没验到。
			if !slices.ContainsFunc(want, func(b ds.StockBar) bool { return b.Mult != 1 }) && c.name != "除权日是接缝前的最后一根" {
				t.Fatalf("这一段里没有除权乘数：%s", fmt.Sprint(first(want)))
			}
		})
	}
}

func first(bars []ds.StockBar) ds.StockBar {
	if len(bars) == 0 {
		return ds.StockBar{}
	}
	return bars[0]
}
