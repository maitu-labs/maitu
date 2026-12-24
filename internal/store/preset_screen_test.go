package store

import (
	"context"
	"maps"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

func ptr(v float64) *float64 { return &v }

// 逐期筛选结果落库：算过的日子不再重建截面，结果与现算相同；历史数据变了才作废，只补最近几天的数据不作废。
func TestSavedScreensResumeAndExpire(t *testing.T) {
	f, ctx := newScanFixture(t), context.Background()
	s := f.s
	for _, code := range f.codes {
		kind := SecStock
		if ds.IsExchangeFund(code) {
			kind = SecFund
		}
		if _, err := s.db.Exec(`INSERT INTO stock_list(code,kind,delisted,last_date,updated_at) VALUES(?,?,0,?,'x')`, code, kind, f.days[len(f.days)-1]); err != nil {
			t.Fatal(err)
		}
	}
	filters := []screen.Filter{{PEMin: ptr(0), PEMax: ptr(30)}, {PBMax: ptr(4)}, {Watched: true}}
	date := intDate(f.days[600])
	open := func(save bool) *MultiFactorSource {
		m := s.MultiFactorSource("2024-01-01", "2025-12-31")
		if save {
			m.SaveScreens(filters)
		}
		return m
	}
	saved := func() (n int) {
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM preset_screen_step`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var plain []map[string]bool
	for _, flt := range filters {
		plain = append(plain, must(open(false).ScreenCodes(ctx, date, flt))(t))
	}
	if len(plain[0]) == 0 || len(plain[1]) == 0 || maps.Equal(plain[0], plain[1]) {
		t.Fatalf("夹具筛不出有意义的结果：%d / %d 只", len(plain[0]), len(plain[1]))
	}
	if saved() != 0 {
		t.Fatal("没有要求落库时不应写入")
	}
	if got := must(open(true).ScreenCodes(ctx, date, filters[0]))(t); !maps.Equal(got, plain[0]) {
		t.Errorf("落库时的结果与现算不同")
	}
	if n := saved(); n != 2 { // 一次截面把两个条件都存下；依赖自选的不存
		t.Fatalf("存了 %d 条，应为 2 条", n)
	}
	// 第二个条件直接用库里的：改掉存下的内容，读回来的就是改过的。
	if _, err := s.db.Exec(`UPDATE preset_screen_step SET codes='600000,000001' WHERE filter LIKE '%pbMax%'`); err != nil {
		t.Fatal(err)
	}
	if got := must(open(true).ScreenCodes(ctx, date, filters[1]))(t); !maps.Equal(got, map[string]bool{"600000": true, "000001": true}) {
		t.Errorf("没有用库里存下的结果：%v", got)
	}
	// 只写最近几天的数据：历史结果照用。
	recent := time.Now().AddDate(0, 0, -3).Format(time.DateOnly)
	if err := s.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"t": {"600108": {{Date: recent, Close: 10, Mult: 1}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := must(open(true).ScreenCodes(ctx, date, filters[1]))(t); len(got) != 2 {
		t.Errorf("只补近几天的数据后不应重算，得到 %d 只", len(got))
	}
	// 改了历史：重算，旧版本的行清掉。
	if err := s.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"t": {"600108": {{Date: "2024-03-01", Close: 10, Mult: 1}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := must(open(true).ScreenCodes(ctx, date, filters[1]))(t); !maps.Equal(got, plain[1]) {
		t.Errorf("历史数据变了以后应重算")
	}
	if n := saved(); n != 2 {
		t.Errorf("旧版本没有清掉：%d 条", n)
	}
	// 最近 30 天内的截面不存。
	if _, ok, err := open(true).savedScreen(ctx, recent, filters[0]); ok || err != nil {
		t.Errorf("近期截面不应落库：ok=%v err=%v", ok, err)
	}
}
