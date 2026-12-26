package store

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/valuation"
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
	if _, err := st.db.Exec(`CREATE TRIGGER fail_reg BEFORE INSERT ON meta WHEN NEW.key GLOB 'screener.pending.*'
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

func TestDailyVersionChanges(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	now := time.Now()
	old := ds.CashDividend{Code: "600519", ExDate: "2020-01-02", ReportDate: "2019-12-31", CashPerShare: 4}
	save := func(rows ...ds.CashDividend) {
		if err := s.SaveCashDividends(ctx, rows); err != nil {
			t.Fatal(err)
		}
	}
	save(old)
	h := must(s.screenerHistoryVersion(ctx))(t)
	v := must(s.AnalyticsVersion(ctx))(t)
	save(old)
	old.ReportDate = ""
	save(old)
	if must(s.AnalyticsVersion(ctx))(t) != v {
		t.Error("重复分红或已确认的分红不应推进版本")
	}
	old.ExDate = now.Format(time.DateOnly)
	save(old)
	for i, name := range []string{"白酒", "白酒", "贵州茅台"} {
		before := must(s.AnalyticsVersion(ctx))(t)
		if err := s.SaveNames(ctx, map[string]string{"600519": name}, now); err != nil {
			t.Fatal(err)
		}
		if (i == 1) != (before == must(s.AnalyticsVersion(ctx))(t)) {
			t.Error("只有实际改名才推进最新版本")
		}
	}
	if h != must(s.screenerHistoryVersion(ctx))(t) {
		t.Error("日常同步不应使历史名单过期")
	}
}

func TestMultiFactorHistoryPendingDuringVersionRead(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	// 卡住行情库的日历读取，让历史写入在版本查询途中登记。
	s.duckRead.SetMaxOpenConns(1)
	conn := must(s.duckRead.Conn(ctx))(t)
	defer conn.Close()
	before := s.duckRead.Stats().WaitCount
	done := make(chan struct{})
	var version string
	var err error
	go func() {
		defer close(done)
		version, err = s.MultiFactorDataVersion(ctx)
	}()
	for deadline := time.Now().Add(5 * time.Second); s.duckRead.Stats().WaitCount == before; {
		if time.Now().After(deadline) {
			t.Fatal("未等到日历读取")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.SetSetting(ctx, pendingScreenerWrite+"test", "20200101"); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	<-done
	if !errors.Is(err, ErrMarketChanging) || version != "" {
		t.Fatalf("历史写入不能按近期写入复用旧体检: %q %v", version, err)
	}
}

func TestIndependentPendingWrites(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	h := must(s.screenerHistoryVersion(ctx))(t)
	if err := s.SetSetting(ctx, "screener.pending.other", "20200101"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600001": {{Date: time.Now().Format(time.DateOnly), Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if v := must(s.AnalyticsVersion(ctx))(t); v != "" {
		t.Error("其他写入还没发布")
	}
	if err := s.recoverScreenerWrite(ctx); err != nil || h == must(s.screenerHistoryVersion(ctx))(t) {
		t.Fatal("未恢复遗留登记", err)
	}
}

func TestRepeatedMarketBatches(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	today := now.Format(time.DateOnly)
	for name, save := range map[string]func(float64) error{
		"bars": func(x float64) error {
			return s.SaveStockBars(ctx, "t", map[string][]ds.StockBar{"600001": {{Date: "2020-01-02", Close: 10, Mult: 1}, {Date: today, Close: x, Mult: 1}}})
		},
		"ext": func(x float64) error {
			return s.SaveStockExt(ctx, map[string][]ds.StockExt{"600002": {{Date: "2020-01-02", Amount: 10}, {Date: today, Amount: x}}})
		},
		"valuation": func(x float64) error {
			_, err := s.SaveValuation(ctx, map[string][]valuation.Row{"600003": {{D: 20200102, TotalMV: new(1e8)}, {D: dateInt(today), TotalMV: &x}}})
			return err
		},
		"fundamental": func(x float64) error {
			return s.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600004", ReportDate: "2019-09-30", Published: "2020-01-02", ROE: new(7.0)},
				{Code: "600004", ReportDate: "2026-09-30", Published: today, ROE: &x}}, time.Now())
		},
		"dividend": func(x float64) error {
			return s.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600005", ExDate: "2020-01-02", CashPerShare: 1}, {Code: "600005", ExDate: today, CashPerShare: x}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := save(11); err != nil {
				t.Fatal(err)
			}
			h, v := must(s.screenerHistoryVersion(ctx))(t), must(s.AnalyticsVersion(ctx))(t)
			if err := save(11); err != nil || v != must(s.AnalyticsVersion(ctx))(t) {
				t.Fatalf("重复写入不应推进版本 %v", err)
			}
			if err := save(12); err != nil || v == must(s.AnalyticsVersion(ctx))(t) || h != must(s.screenerHistoryVersion(ctx))(t) {
				t.Fatalf("只有近期变化时只推进最新版本 %v", err)
			}
		})
	}
}

func TestTotalReturnAndPublicationCorrections(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	today, old := now.Format(time.DateOnly), now.AddDate(0, -6, 0).Format(time.DateOnly)
	h := func() string { return must(s.screenerHistoryVersion(ctx))(t) }
	v := func() string { return must(s.MultiFactorDataVersion(ctx))(t) }
	points := []ds.Point{{Date: old, Value: 111}, {Date: today, Value: 123}}
	write := func() {
		t.Helper()
		if _, err := s.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", points, now); err != nil {
			t.Fatal(err)
		}
	}
	write()
	history, version := h(), v()
	now = now.Add(time.Hour)
	write()
	if h() != history || v() != version {
		t.Error("只变抓取时间不应重算")
	}
	points[1].Value++
	write()
	if h() != history || v() == version {
		t.Error("只改近期全收益只推进最新版本")
	}
	points[0].Value++
	write()
	if h() == history {
		t.Error("同一抓取时间修订历史全收益后不能继续放行旧体检")
	}
	history = h()
	if err := s.ReplacePoints(ctx, ds.CNHS300TRClose, "csindex", points[1:], now); err != nil || h() == history {
		t.Fatalf("删除旧实值也影响历史 %v", err)
	}
	period := now.AddDate(0, -8, 0).Format(time.DateOnly)
	for i, save := range []func(string) error{
		func(pub string) error {
			return s.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600001", ReportDate: period, Published: pub, ROE: new(2.0)}}, now)
		},
		func(pub string) error {
			return s.SaveFinFile(ctx, ds.FinFile{Name: "test", Period: period}, []ds.FinReport{{Code: "600002", Period: period, Published: pub, ROE: new(2.0)}}, now)
		},
	} {
		if err := save(old); err != nil {
			t.Fatal(err)
		}
		history = h()
		if err := save(today); err != nil || h() == history {
			t.Errorf("财报来源 %d 公告日后移仍要按旧日失效 %v", i, err)
		}
	}
}
