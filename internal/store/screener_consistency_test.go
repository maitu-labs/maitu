package store

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestScreenerForwardRequiresFullMarketDay(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	codes := marketCodes(StockUniverseMin)
	seedMarketList(t, st, codes)
	days := dayRange("2024-01-01", 21)
	insertDatedBars(t, st, codes[0], days[:20], constSeries(20, 10), constSeries(20, 1))
	insertDatedBars(t, st, "510300", days[20:], []float64{1}, []float64{1})
	if _, err := st.db.Exec("UPDATE stock_list SET last_date=? WHERE kind='stock'", days[19]); err != nil {
		t.Fatal(err)
	}
	rows := []ScreenerRow{{Code: codes[0]}}
	out, err := st.FillScreenerForwardReturns(ctx, intDate(days[0]), nil, rows)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Ret20Fwd != nil || out.Horizons[0].Sample != 0 || out.Horizons[0].AvgRet != nil {
		t.Fatalf("第 20 天只有 ETF 日线 %+v", out.Horizons[0])
	}
}

func TestScreenerForwardExactBenchmark(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	days := dayRange("2024-01-01", 61)
	insertDatedBars(t, st, "600001", days, constSeries(61, 10), constSeries(61, 1))
	write := func(src string, pts ...ds.Point) {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, src, pts, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	read := func() ScreenerHorizonStat {
		out, err := st.FillScreenerForwardReturns(ctx, intDate(days[0]), nil, []ScreenerRow{{Code: "600001"}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Horizons[0]
	}
	write("csindex", ds.Point{Date: "2023-12-31", Value: 90}, ds.Point{Date: intDate(days[19]), Value: 101})
	if h := read(); h.BenchRet != nil || h.Alpha != nil || h.Sample != 1 {
		t.Errorf("缺起终点 %+v", h)
	}
	write("csindex", ds.Point{Date: intDate(days[0]), Value: 100})
	if h := read(); h.BenchRet != nil || h.Alpha != nil {
		t.Errorf("缺终点 %+v", h)
	}
	write("csindex", ds.Point{Date: intDate(days[20]), Value: 0})
	write("eastmoney", ds.Point{Date: intDate(days[20]), Value: 110})
	if h := read(); h.BenchRet != nil || h.Alpha != nil {
		t.Errorf("不得混入非中证数据 %+v", h)
	}
	write("csindex", ds.Point{Date: intDate(days[20]), Value: 120})
	if h := read(); h.BenchRet == nil || *h.BenchRet != .2 {
		t.Errorf("同日优先级 %+v", h)
	}
}

func TestScreenerAmountMustMatchBothDates(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	codes := []string{"600001", "600002", "600003"}
	seedMarketList(t, st, codes)
	saveMarketDays(t, st, codes, "2025-12-29")
	saveMarketDays(t, st, codes[2:], "2025-12-30")
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{codes[0]: {{Date: "2025-12-30", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.BuildScreenerSnapshotAt(ctx, "2025-12-30")
	if err != nil || len(rows) != 3 {
		t.Fatal(err, len(rows))
	}
	if rows[0].Amount != nil || rows[1].Amount != nil || rows[2].Amount == nil || math.Abs(*rows[2].Amount-.1) > 1e-9 {
		t.Fatalf("缺金额、停牌、正常交易的金额 %v %v %v", rows[0].Amount, rows[1].Amount, rows[2].Amount)
	}
}

func TestScreenerSnapshotReplacesSameDay(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	a, b := ScreenerRow{Code: "600001"}, ScreenerRow{Code: "600002"}
	for _, rows := range [][]ScreenerRow{{a, b}, {a}, {b, b}, nil} {
		if err := st.SaveScreenerSnapshot(ctx, "2025-01-03", rows); err != nil {
			t.Fatal(err)
		}
		got, _, hit, err := st.LoadScreenerSnapshot(ctx)
		sameCode := func(x, y ScreenerRow) bool { return x.Code == y.Code }
		if err != nil || hit != (len(rows) > 0) || !slices.EqualFunc(got, slices.CompactFunc(rows, sameCode), sameCode) {
			t.Errorf("写入 %v 命中 %v 读出 %v 错误 %v", rows, hit, got, err)
		}
	}
	if v, err := st.screenerHistoryVersion(ctx); err != nil || strings.HasSuffix(v, "+a3") {
		t.Fatalf("历史截面旧口径 %q %v", v, err)
	}
}

func TestStockDatesRestrictedWindow(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	codes := []string{"600001", "600002"}
	seedMarketList(t, s, codes)
	saveMarketDays(t, s, append(codes, "510300"), "2022-01-05", "2024-01-05", "2026-01-05", "2026-01-06")
	dates, err := s.StockDates(ctx, "stock", "2026-01-05")
	if err != nil || len(dates) != 2 || !slices.Equal(dates[codes[0]], []string{"2026-01-05", "2026-01-06"}) {
		t.Fatal(dates, err)
	}
	if !duckDialect() {
		rows, err := s.duckRead.QueryContext(ctx, "EXPLAIN QUERY PLAN "+stockDatesByCode, codes[0], 20260105)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if !rows.Next() {
			t.Fatal("没有查询计划")
		}
		var id, parent, aux int
		var plan string
		if err := rows.Scan(&id, &parent, &aux, &plan); err != nil || !strings.Contains(plan, "SEARCH stock_bar") {
			t.Fatal(plan, err)
		}
	}
}

func TestPendingWriteBlocksAllSnapshots(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	day := "2025-01-03"
	rows := []ScreenerRow{{Code: "600001"}}
	if err := st.SaveScreenerSnapshot(ctx, day, rows); err != nil {
		t.Fatal(err)
	}
	q, err := st.factorResearchQuery(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	st.saveFactorResearch(ctx, q, `{"samples":7}`)
	if _, err := st.db.Exec(`CREATE TRIGGER fail_reg BEFORE INSERT ON meta WHEN NEW.key='screener.pending'
		BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
		t.Fatal(err)
	}
	save := func() error {
		return st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600001": {{Date: day, Close: 10, Mult: 1}}})
	}
	if err := save(); err == nil {
		t.Fatal("登记失败仍允许写行情")
	}
	if bars, err := st.StockBars(ctx, "600001", ""); err != nil || len(bars) != 0 {
		t.Fatal(bars, err)
	}
	if _, err := st.db.Exec(`DROP TRIGGER fail_reg;
		CREATE TRIGGER fail_version BEFORE INSERT ON meta WHEN NEW.key='screener.data_version'
		BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
		t.Fatal(err)
	}
	if err := save(); err == nil || !st.AnalyticsVersionLost() {
		t.Fatal(err)
	}
	if _, _, hit, err := st.LoadScreenerSnapshot(ctx); hit || err != nil {
		t.Fatal("选股快照命中旧版本", err)
	}
	if _, hit, err := st.FactorResearchCached(ctx, "", ""); hit || err != nil {
		t.Fatal("因子研究命中旧版本", err)
	}
}
