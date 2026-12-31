package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type fakeScanClient struct {
	pages  [][]tdx.ListQuote
	boards []tdx.BoardQuote
	calls  []uint16
	failAt int // 第几次 ListPage 调用失败（从 1 起；0 表示不失败）
	closed int
}

func (f *fakeScanClient) ListPage(start, count uint16) ([]tdx.ListQuote, error) {
	f.calls = append(f.calls, start)
	if f.failAt > 0 && len(f.calls) == f.failAt {
		return nil, errors.New("i/o timeout")
	}
	i := int(start) / int(count)
	if i >= len(f.pages) {
		return nil, nil
	}
	return f.pages[i], nil
}

func (f *fakeScanClient) IndustryBoards() ([]tdx.BoardQuote, error) { return f.boards, nil }
func (f *fakeScanClient) Close() error                              { f.closed++; return nil }

func fullPage(market uint8, startCode int) []tdx.ListQuote {
	out := make([]tdx.ListQuote, tdx.ScanPageSize)
	for i := range out {
		code := 600000 + startCode + i
		out[i] = tdx.ListQuote{Market: market, Code: itoa6(code), Price: 10.1, PreClose: 10, High: 10.2, Amount: 1e6}
	}
	return out
}

func itoa6(n int) string {
	b := []byte("000000")
	for i := 5; i >= 0; i-- {
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b)
}

func TestSummarizeMarketLimitsAndBreadth(t *testing.T) {
	items := []tdx.ListQuote{
		{Market: tdx.MarketSH, Code: "600000", Price: 11.00, PreClose: 10.00, High: 11.00, Amount: 1e8}, // 主板涨停
		{Market: tdx.MarketSH, Code: "600001", Price: 10.50, PreClose: 10.00, High: 11.00, Amount: 1e8}, // 炸板
		{Market: tdx.MarketSZ, Code: "000001", Price: 9.00, PreClose: 10.00, High: 10.00, Amount: 2e8},  // 主板跌停
		{Market: tdx.MarketSZ, Code: "300001", Price: 12.00, PreClose: 10.00, High: 12.00, Amount: 1e8}, // 创业板 20% 涨停
		{Market: tdx.MarketSZ, Code: "300002", Price: 11.00, PreClose: 10.00, High: 11.00, Amount: 1e8}, // 创业板涨 10% 不是涨停
		{Market: tdx.MarketSZ, Code: "000002", Price: 10.50, PreClose: 10.00, High: 10.50, Amount: 1e8}, // ST 涨 5%：2026-07-06 前是涨停
		{Market: tdx.MarketBJ, Code: "920001", Price: 13.00, PreClose: 10.00, High: 13.00, Amount: 5e7}, // 北交所 30% 涨停
		{Market: tdx.MarketSH, Code: "600002", Price: 10.00, PreClose: 10.00, High: 10.00, Amount: 1e7}, // 平盘
		{Market: tdx.MarketSH, Code: "600003", Price: 0, PreClose: 10.00, Amount: 0},                    // 停牌
		{Market: tdx.MarketSH, Code: "600004", Price: 10, PreClose: 0, Amount: 1},                       // 无昨收（新股首日前）不计
		{Market: tdx.MarketSH, Code: "600000", Price: 11.00, PreClose: 10.00, Amount: 1e8},              // 重复，不计
	}
	stocks, b := SummarizeMarket(items, map[string]string{"000002": "*ST 测试"}, "2026-07-03")
	if b.Total != 9 || len(stocks) != 9 {
		t.Fatalf("total=%d stocks=%d", b.Total, len(stocks))
	}
	if b.LimitUp != 4 || b.LimitDown != 1 || b.Broken != 1 {
		t.Fatalf("涨停 %d 跌停 %d 炸板 %d", b.LimitUp, b.LimitDown, b.Broken)
	}
	if _, after := SummarizeMarket(items, map[string]string{"000002": "*ST 测试"}, "2026-07-06"); after.LimitUp != 3 || after.LimitDown != 1 || after.Broken != 1 {
		t.Fatalf("主板 ST 放宽到 10%% 之后：%+v", after)
	}
	if b.Up != 6 || b.Down != 1 || b.Flat != 1 || b.Halted != 1 {
		t.Fatalf("up %d down %d flat %d halted %d", b.Up, b.Down, b.Flat, b.Halted)
	}
	if b.AmountSH != 2.1e8 || b.AmountSZ != 5e8 || b.AmountBJ != 5e7 {
		t.Fatalf("成交额 sh %v sz %v bj %v", b.AmountSH, b.AmountSZ, b.AmountBJ)
	}
	if pct, ok := stocks["300001"].Pct(); !ok || pct < 0.199 || pct > 0.201 {
		t.Fatalf("pct %v %v", pct, ok)
	}
}

func TestHomeMarketScanPagesUntilShortPage(t *testing.T) {
	short := fullPage(tdx.MarketSZ, 1000)[:5]
	f := &fakeScanClient{pages: [][]tdx.ListQuote{fullPage(tdx.MarketSH, 0), fullPage(tdx.MarketSH, 100), short},
		boards: []tdx.BoardQuote{{Code: "881001", Name: "银行", Price: 1010, PreClose: 1000}}}
	h := NewHomeMarket(nil)
	h.gap = 0
	h.logf = func(string, ...any) {}
	h.SetNewClient(func() tdx.MarketScanClient { return f })
	var published int
	h.OnSnapshot(func(*HomeMarketSnapshot) { published++ })
	h.ScanNow(context.Background())
	st := h.Status()
	if st.Snapshot == nil || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
	if st.Snapshot.Pages != 3 || len(f.calls) != 3 || f.calls[2] != 160 {
		t.Fatalf("pages %d calls %v", st.Snapshot.Pages, f.calls)
	}
	if st.Snapshot.Breadth.Total != 165 || len(st.Snapshot.Boards) != 1 || published != 1 {
		t.Fatalf("total %d boards %d published %d", st.Snapshot.Breadth.Total, len(st.Snapshot.Boards), published)
	}
	// 下一轮第 2 页失败：保留上一轮快照、记录原因、断开连接下次重连。
	f2 := &fakeScanClient{pages: f.pages, failAt: 2}
	h.closeClient()
	h.SetNewClient(func() tdx.MarketScanClient { return f2 })
	h.ScanNow(context.Background())
	st2 := h.Status()
	if st2.Snapshot != st.Snapshot || st2.LastError == "" || f2.closed == 0 || published != 1 {
		t.Fatalf("失败轮应保留旧快照：%+v closed=%d", st2, f2.closed)
	}
}

func TestHomeMarketRetryWithoutSnapshot(t *testing.T) {
	ctx := t.Context()
	h := NewHomeMarket(nil)
	h.logf = func(string, ...any) {}
	now := time.Date(2026, 12, 26, 9, 30, 0, 0, ds.Shanghai)
	h.now = func() time.Time { return now }
	h.SetNewClient(func() tdx.MarketScanClient { return &fakeScanClient{failAt: 1} })
	for _, seconds := range []int{30, 60, 120, 240, 300, 300} {
		h.ScanNow(ctx)
		delay := time.Duration(seconds) * time.Second
		want := now.Add(delay)
		if !h.Status().NextRetry.Equal(want) || h.due(ctx) || h.nextWake() != min(h.every, delay) {
			t.Fatalf("重试应在 %v，状态 %+v", want, h.Status())
		}
		now = want.Add(-time.Second)
		if h.due(ctx) || h.nextWake() != time.Second {
			t.Fatal("重复请求不应提前或延迟重试")
		}
		now = want
		if !h.due(ctx) {
			t.Fatal("到点应当重试")
		}
	}
	h.SetNewClient(func() tdx.MarketScanClient {
		return &fakeScanClient{pages: [][]tdx.ListQuote{fullPage(tdx.MarketSH, 0)[:5]}}
	})
	h.ScanNow(ctx)
	if st := h.Status(); st.Snapshot == nil || !st.NextRetry.IsZero() || h.backoff != 0 || h.nextWake() != h.every {
		t.Fatalf("成功后应清除重试状态：%+v", st)
	}
}

func TestHomeMarketRetryWithRestoredSnapshotOrDuringTrading(t *testing.T) {
	ctx := t.Context()
	h := NewHomeMarket(nil)
	h.logf = func(string, ...any) {}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, ds.Shanghai)
	h.now = func() time.Time { return now }
	h.SetNewClient(func() tdx.MarketScanClient { return &fakeScanClient{failAt: 1} })
	h.restored = &HomeMarketSnapshot{}
	h.ScanNow(ctx)
	now = now.Add(time.Minute)
	if !h.Status().NextRetry.IsZero() || h.due(ctx) {
		t.Fatal("已有磁盘快照时维持休市扫描频率")
	}
	h.restored = nil
	now = now.AddDate(0, 0, -1)
	for _, delay := range []time.Duration{30 * time.Second, time.Minute, time.Minute} {
		h.ScanNow(ctx)
		if !h.Status().NextRetry.Equal(now.Add(delay)) {
			t.Fatalf("盘中重试间隔应为 %v", delay)
		}
		now = now.Add(delay)
	}
}

func TestHomeMarketDue(t *testing.T) {
	h := NewHomeMarket(nil)
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ds.Shanghai)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	ctx := context.Background()
	h.now = func() time.Time { return at("2026-12-11 20:00") } // 周五晚上
	if !h.due(ctx) {
		t.Fatal("还没有快照时应补扫一轮")
	}
	h.snap = &HomeMarketSnapshot{AsOf: at("2026-12-11 15:06")}
	if h.due(ctx) {
		t.Fatal("收盘后已定格，不再扫")
	}
	h.snap = &HomeMarketSnapshot{AsOf: at("2026-12-11 14:59")}
	if !h.due(ctx) {
		t.Fatal("收盘后还没定格，应补一轮")
	}
	h.now = func() time.Time { return at("2026-12-11 10:30") }
	if !h.due(ctx) {
		t.Fatal("交易时段每轮都扫")
	}
	h.now = func() time.Time { return at("2026-12-12 10:30") } // 周六
	h.snap = &HomeMarketSnapshot{AsOf: at("2026-12-11 15:06")}
	if h.due(ctx) {
		t.Fatal("周末有快照时不扫")
	}
}

func TestAmountCurveCompare(t *testing.T) {
	h := NewHomeMarket(nil)
	day1 := func(hm string) time.Time {
		v, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-10 "+hm, ds.Shanghai)
		return v
	}
	day2 := func(hm string) time.Time {
		v, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-11 "+hm, ds.Shanghai)
		return v
	}
	for _, p := range []struct {
		at     time.Time
		amount float64
	}{{day1("09:31"), 1e10}, {day1("10:00"), 3e11}, {day1("15:01"), 9e11}} {
		h.recordCurveLocked(&HomeMarketSnapshot{AsOf: p.at, Breadth: HomeBreadth{AmountSH: p.amount / 2, AmountSZ: p.amount / 2}})
	}
	// 盘前的点（上一交易日收盘数据）不记。
	if persist := h.recordCurveLocked(&HomeMarketSnapshot{AsOf: day2("09:20"), Breadth: HomeBreadth{AmountSH: 1}}); persist || h.curves.Today.Day != "2026-12-10" {
		t.Fatalf("盘前不应换日：%+v", h.curves.Today)
	}
	h.recordCurveLocked(&HomeMarketSnapshot{AsOf: day2("10:02"), Breadth: HomeBreadth{AmountSH: 2e11}})
	if h.curves.Prev.Day != "2026-12-10" || h.curves.Today.Day != "2026-12-11" {
		t.Fatalf("换日：prev %s today %s", h.curves.Prev.Day, h.curves.Today.Day)
	}
	same, total, day, ok, full := h.AmountCompare("2026-12-11", day2("10:02"))
	if !ok || !full || same != 3e11 || total != 9e11 || day != "2026-12-10" {
		t.Fatalf("同时对比：%v %v %v %v", same, total, day, ok)
	}
	// 上一交易日那段时间没有扫描（相隔超过 10 分钟）就不比。
	if _, _, _, ok, _ := h.AmountCompare("2026-12-11", day2("14:00")); ok {
		t.Fatal("14:00 离上一交易日最近的点（10:00）太远，不应给出同时对比")
	}
}

// v5：周末快照的数据是周五（2026-12-11）收盘：只能和周四的曲线比，不能拿周五自己的曲线比（以前是“今天 = 周五全天、上一交易日 = 周五”）。
func TestAmountCompareNeverUsesTheDataDayItself(t *testing.T) {
	h := NewHomeMarket(nil)
	pts := func(total float64) []AmountPoint {
		return []AmountPoint{{Minute: 10 * 60, Amount: total / 3}, {Minute: 13*60 + 36, Amount: total * 0.7}, {Minute: 15 * 60, Amount: total}}
	}
	h.curves = amountCurves{Today: amountCurve{Day: "2026-12-11", Points: pts(1.35e12)}, Prev: amountCurve{Day: "2026-12-10", Points: pts(1.2e12)}}
	sat := time.Date(2026, 12, 12, 13, 36, 0, 0, ds.Shanghai)
	if same, total, day, _, _ := h.AmountCompare("2026-12-11", sat); day != "2026-12-10" || total != 1.2e12 || same != 1.2e12*0.7 {
		t.Fatalf("周六看周五：基准应是周四：%v %v %v", same, total, day)
	}
	// 周末重启：保存的“今天”（周五）挪成了上一条曲线，早于周五的曲线没有了：不给对比，由调用方用日线兜底。
	h.curves = amountCurves{Prev: amountCurve{Day: "2026-12-11", Points: pts(1.35e12)}}
	if _, total, day, ok, _ := h.AmountCompare("2026-12-11", sat); day != "" || total != 0 || ok {
		t.Fatalf("只有周五自己的曲线时不能拿来比：%v %v %v", total, day, ok)
	}
	// 周一盘中：数据日是周一，周五的曲线就是上一交易日。
	mon := time.Date(2026, 12, 14, 13, 36, 0, 0, ds.Shanghai)
	if same, _, day, ok, _ := h.AmountCompare("2026-12-14", mon); !ok || day != "2026-12-11" || same != 1.35e12*0.7 {
		t.Fatalf("周一和周五同一时刻比：%v %v %v", same, day, ok)
	}
}

// 休市日的扫描（数据是上一交易日收盘）不记成当天的成交曲线。
func TestHomeMarketHolidayScanDoesNotRecordCurve(t *testing.T) {
	h := NewHomeMarket(nil)
	h.gap = 0
	h.logf = func(string, ...any) {}
	h.now = func() time.Time { return time.Date(2026, 12, 12, 13, 36, 0, 0, ds.Shanghai) } // 周六
	h.curves = amountCurves{Today: amountCurve{Day: "2026-12-11", Points: []AmountPoint{{Minute: 15 * 60, Amount: 1.35e12}}}}
	h.SetNewClient(func() tdx.MarketScanClient {
		return &fakeScanClient{pages: [][]tdx.ListQuote{{{Market: tdx.MarketSH, Code: "600000", Price: 10.1, PreClose: 10, Amount: 1.35e12}}}}
	})
	h.ScanNow(context.Background())
	if st := h.Status(); st.Snapshot == nil {
		t.Fatalf("周六也要有快照（周五收盘）：%+v", st)
	}
	if h.curves.Today.Day != "2026-12-11" || h.curves.Prev.Day != "" {
		t.Fatalf("周六的扫描不应换日、不应记曲线：%+v", h.curves)
	}
}

// 开盘前（集合竞价没撮合之前）全市场都没有成交：这一轮不替换快照，不用一屏 0 冒充今天。
func TestHomeMarketScanBeforeOpenKeepsPreviousSnapshot(t *testing.T) {
	noTrades := []tdx.ListQuote{
		{Market: tdx.MarketSH, Code: "600000", Price: 10, PreClose: 10, Amount: 0},
		{Market: tdx.MarketSZ, Code: "000001", Price: 0, PreClose: 12, Amount: 0},
	}
	h := NewHomeMarket(nil)
	h.gap = 0
	h.logf = func(string, ...any) {}
	h.SetNewClient(func() tdx.MarketScanClient { return &fakeScanClient{pages: [][]tdx.ListQuote{noTrades}} })
	h.ScanNow(context.Background())
	if st := h.Status(); st.Snapshot != nil || !st.NoTrades || st.LastError != "" {
		t.Fatalf("没有成交时不应生成快照：%+v", st)
	}
	prev := &HomeMarketSnapshot{Day: "2026-12-10"}
	h.snap = prev
	h.ScanNow(context.Background())
	if st := h.Status(); st.Snapshot != prev || !st.NoTrades {
		t.Fatalf("开盘前保留上一交易日收盘的快照：%+v", st)
	}
	h.closeClient()
	h.SetNewClient(func() tdx.MarketScanClient {
		return &fakeScanClient{pages: [][]tdx.ListQuote{{{Market: tdx.MarketSH, Code: "600000", Price: 10.1, PreClose: 10, Amount: 1e6}}}}
	})
	h.ScanNow(context.Background())
	if st := h.Status(); st.Snapshot == prev || st.NoTrades || st.Snapshot.Breadth.Up != 1 {
		t.Fatalf("有成交后换成新快照：%+v", st)
	}
}

// 旧版本在周六记过一条“周六”曲线（数据其实是周五的）：重启加载时丢掉，周一不会拿“周六”当上一交易日。
func TestLoadCurvesDropsHolidayCurves(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "curves.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	saved := amountCurves{Today: amountCurve{Day: "2026-12-12", Points: []AmountPoint{{Minute: 13*60 + 36, Amount: 1.35e12}}},
		Prev: amountCurve{Day: "2026-12-11", Points: []AmountPoint{{Minute: 15 * 60, Amount: 1.35e12}}}}
	raw, _ := json.Marshal(saved)
	if err := st.SetSetting(t.Context(), homeCurveSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	h := NewHomeMarket(st)
	h.now = func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, ds.Shanghai) }
	h.loadCurves(t.Context())
	if h.curves.Today.Day != "" || h.curves.Prev.Day != "2026-12-11" {
		t.Fatalf("周六的曲线应丢掉，周五留作上一交易日：%+v", h.curves)
	}
}

// 周末重启：保存的周五（今天）与周四（上一条）都留着，周六看周五较周四仍有曲线可用（以前重启时把周四挤掉了）。
func TestLoadCurvesKeepsBothTradingDaysAcrossRestart(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "curves2.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	saved := amountCurves{Today: amountCurve{Day: "2026-12-11", Points: []AmountPoint{{Minute: 15 * 60, Amount: 1.35e12}}},
		Prev: amountCurve{Day: "2026-12-10", Points: []AmountPoint{{Minute: 15 * 60, Amount: 1.2e12}}}}
	raw, _ := json.Marshal(saved)
	if err := st.SetSetting(t.Context(), homeCurveSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	h := NewHomeMarket(st)
	h.now = func() time.Time { return time.Date(2026, 12, 12, 14, 47, 0, 0, ds.Shanghai) }
	h.loadCurves(t.Context())
	if _, total, day, _, full := h.AmountCompare("2026-12-11", h.now()); day != "2026-12-10" || total != 1.2e12 || !full {
		t.Fatalf("周六重启后周五较周四：%v %v %v", total, day, full)
	}
}

// 新装当天收盘后只扫一轮，那时名称和估值还没同步：ST 会按 10% 判断、云图没有市值。等本地有了，用同一份行情补算，不重新联网。
func TestHomeMarketFillsNamesAndCapsAfterEarlyScan(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 3, 23, 39, 0, 0, ds.Shanghai) // 主板 ST 还是 5% 的最后一个交易日：名称影响涨跌停判断
	h := NewHomeMarket(st)
	h.gap = 0
	h.logf = func(string, ...any) {}
	h.now = func() time.Time { return now }
	scans, pushed := 0, 0
	h.OnSnapshot(func(*HomeMarketSnapshot) { pushed++ })
	h.SetNewClient(func() tdx.MarketScanClient {
		scans++
		return &fakeScanClient{pages: [][]tdx.ListQuote{{
			{Market: tdx.MarketSH, Code: "600000", Price: 10.5, PreClose: 10, High: 10.6, Low: 10, Amount: 1e6},
			{Market: tdx.MarketSZ, Code: "000002", Price: 9.5, PreClose: 10, High: 10, Low: 9.5, Amount: 1e6},
		}}}
	})
	h.ScanNow(ctx)
	first := h.Status().Snapshot
	if first == nil || first.Breadth.LimitDown != 0 || first.CapsDay != 0 || !first.lacksNames() || !first.LacksCaps() {
		t.Fatalf("名称和估值都还没有：%+v", first)
	}
	h.fillBases(ctx)
	if h.Status().Snapshot != first || pushed != 1 {
		t.Fatal("本地还没有新数据时不应换快照、不应推送")
	}

	if err := st.SaveNames(ctx, map[string]string{"600000": "浦发银行", "000002": "*ST 测试"}, now); err != nil {
		t.Fatal(err)
	}
	h.fillBases(ctx)
	second := h.Status().Snapshot
	if second.Breadth.LimitDown != 1 || second.Breadth.Down != first.Breadth.Down || second.Breadth.AmountSZ != first.Breadth.AmountSZ || !second.AsOf.Equal(first.AsOf) || pushed != 2 {
		t.Fatalf("有名称后 ST 应按 5%% 判断，其余不变：%+v", second.Breadth)
	}

	mv := 1e9
	bar := func(code string) map[string][]ds.StockBar {
		return map[string][]ds.StockBar{code: {{Date: "2026-07-02", Close: 10, Mult: 1}}}
	}
	for _, code := range []string{"600000", "000002"} {
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"test": bar(code)}, map[string][]ds.StockExt{code: {{Date: "2026-07-02", TotalMV: &mv, FloatMV: &mv}}}); err != nil {
			t.Fatal(err)
		}
	}
	h.fillBases(ctx)
	if h.Status().Snapshot != second {
		t.Fatal("没到重试间隔不应反复查市值")
	}
	now = now.Add(homeCapsRetry)
	h.fillBases(ctx)
	third := h.Status().Snapshot
	if third.CapsDay != 20260702 || third.Stocks["600000"].TotalMV <= 0 || third.Breadth.LimitDown != 1 || third.lacksNames() || third.LacksCaps() || pushed != 3 {
		t.Fatalf("有估值后应补上市值：%+v %+v", third, third.Stocks)
	}
	h.fillBases(ctx)
	if h.Status().Snapshot != third || scans != 1 {
		t.Fatalf("补齐后不应再动，也不应重新联网：扫了 %d 次", scans)
	}
}

// 新装当天估值分批入库：补算赶在中途时只有一部分股票有市值，其余入库后要接着补上；少数一直没有估值的不会让它没完没了地查。
func TestHomeMarketKeepsFillingCapsWhileValuationLands(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 23, 23, 39, 0, 0, ds.Shanghai)
	h := NewHomeMarket(st)
	h.gap = 0
	h.logf = func(string, ...any) {}
	h.now = func() time.Time { return now }
	names := map[string]string{}
	var page []tdx.ListQuote
	for i := range 10 {
		code := fmt.Sprintf("60000%d", i)
		names[code] = "测试" + code
		page = append(page, tdx.ListQuote{Market: tdx.MarketSH, Code: code, Price: 10, PreClose: 10, High: 10, Low: 10, Amount: 1e6})
	}
	if err := st.SaveNames(ctx, names, now); err != nil {
		t.Fatal(err)
	}
	h.SetNewClient(func() tdx.MarketScanClient { return &fakeScanClient{pages: [][]tdx.ListQuote{page}} })
	mv := 1e9
	land := func(from, to int) { // 估值入库一批
		t.Helper()
		bars, ext := map[string][]ds.StockBar{}, map[string][]ds.StockExt{}
		for _, q := range page[from:to] {
			bars[q.Code] = []ds.StockBar{{Date: "2026-12-22", Close: 10, Mult: 1}}
			ext[q.Code] = []ds.StockExt{{Date: "2026-12-22", TotalMV: &mv, FloatMV: &mv}}
		}
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"test": bars}, ext); err != nil {
			t.Fatal(err)
		}
	}
	capped := func() (n int) {
		for _, s := range h.Status().Snapshot.Stocks {
			if s.TotalMV > 0 {
				n++
			}
		}
		return n
	}
	h.ScanNow(ctx)
	land(0, 3)
	now = now.Add(homeCapsRetry)
	h.fillBases(ctx)
	if n := capped(); n != 3 {
		t.Fatalf("中途补算应有 3 只：%d", n)
	}
	land(3, 9)
	now = now.Add(homeCapsRetry)
	h.fillBases(ctx)
	if n := capped(); n != 9 {
		t.Fatalf("其余入库后应接着补上，有市值的 %d 只", n)
	}

	// 剩下 1 只一直没有估值：再取一次没有变多就停，之后不再查库、不换快照。
	if !h.Status().CapsPending {
		t.Fatal("刚变多过，应再取一次")
	}
	for range 3 {
		now = now.Add(homeCapsRetry)
		h.fillBases(ctx)
	}
	last := h.Status().Snapshot
	if st := h.Status(); st.CapsPending || !last.LacksCaps() || h.capsDue(last.Day) {
		t.Fatalf("没有再变多应停下：%+v", st.CapsPending)
	}
	tried := h.capsTry
	now = now.Add(24 * time.Hour)
	h.fillBases(ctx)
	if h.capsTry != tried || h.Status().Snapshot != last {
		t.Fatal("停下后不应再查")
	}

	// 停下以后估值又写入了一段（两片之间隔了很久）：不等重试间隔，下一次就补上。
	land(9, 10)
	h.CapsUpdated()
	h.fillBases(ctx)
	if s := h.Status().Snapshot; capped() != 10 || s.LacksCaps() || s.Version() == last.Version() || !s.AsOf.Equal(last.AsOf) {
		t.Fatalf("新写入的应补上：%d 只，%s", capped(), s.Version())
	}
}

// 盘中扫描也一样：估值中途取到的基数不会用一整天；同一天里市值日期只会往后走一次，不会来回变。
func TestHomeMarketCapBasesRefreshDuringSession(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, ds.Shanghai)
	h := NewHomeMarket(st)
	h.now = func() time.Time { return now }
	mv := 1e9
	land := func(day string, codes ...string) {
		t.Helper()
		ext := map[string][]ds.StockExt{}
		for _, c := range codes {
			ext[c] = []ds.StockExt{{Date: day, TotalMV: &mv, FloatMV: &mv}}
		}
		if err := st.SaveStockExt(ctx, ext); err != nil {
			t.Fatal(err)
		}
	}
	all := []string{"600000", "600001", "600002"}
	land("2026-12-21", all...)
	var modes []int
	step := func(wantLen int) {
		t.Helper()
		now = now.Add(homeCapsRetry)
		caps, mode := h.capBases(ctx, "2026-12-23")
		if len(caps) != wantLen {
			t.Fatalf("基数 %d 只，应为 %d", len(caps), wantLen)
		}
		modes = append(modes, mode)
	}
	step(3)
	for _, c := range all { // 上一交易日的估值一批一批到
		land("2026-12-22", c)
		h.CapsUpdated()
		step(3)
	}
	land("2026-12-23", all...) // 当天只有估值、缺少同日收盘，不用来换算当天
	h.CapsUpdated()
	step(3)
	if want := []int{20261221, 20261221, 20261222, 20261222, 20261222}; !slices.Equal(modes, want) {
		t.Fatalf("市值日期 %v，应为 %v", modes, want)
	}
}

// 首页涨跌停按行情所属的交易日判断，不按扫描时刻：周末、开盘前扫到的是上一交易日的收盘。
func TestHomeMarketLimitsUseQuoteDay(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "quoteday.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if err := st.SaveNames(ctx, map[string]string{"002514": "*ST宝馨"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   time.Time
		day  string
		down int
	}{
		{time.Date(2026, 7, 3, 15, 6, 0, 0, ds.Shanghai), "2026-07-03", 1},
		{time.Date(2026, 7, 4, 10, 0, 0, 0, ds.Shanghai), "2026-07-03", 1}, // 周六
		{time.Date(2026, 7, 5, 22, 0, 0, 0, ds.Shanghai), "2026-07-03", 1}, // 周日
		{time.Date(2026, 7, 6, 8, 30, 0, 0, ds.Shanghai), "2026-07-03", 1}, // 周一开盘前，还是周五的收盘
		{time.Date(2026, 7, 6, 9, 24, 0, 0, ds.Shanghai), "2026-07-03", 1}, // 集合竞价撮合前
		{time.Date(2026, 7, 6, 9, 25, 0, 0, ds.Shanghai), "2026-07-06", 0},
		{time.Date(2026, 7, 6, 23, 0, 0, 0, ds.Shanghai), "2026-07-06", 0},
		{time.Date(2026, 10, 3, 12, 0, 0, 0, ds.Shanghai), "2026-09-30", 0}, // 国庆休市
	} {
		h := NewHomeMarket(st)
		h.gap = 0
		h.now = func() time.Time { return c.at }
		h.SetNewClient(func() tdx.MarketScanClient {
			return &fakeScanClient{pages: [][]tdx.ListQuote{{{Market: tdx.MarketSZ, Code: "002514", Price: 9.5, PreClose: 10, High: 10, Low: 9.5, Amount: 1e6}}}}
		})
		h.ScanNow(ctx)
		if s := h.Status().Snapshot; s == nil || s.QuoteDay != c.day || s.Breadth.LimitDown != c.down {
			t.Errorf("%s：%+v，应为 %s、跌停 %d", c.at.Format(time.DateTime), s, c.day, c.down)
		}
	}
}

func TestHomeMarketRefreshesCompleteCaps(t *testing.T) {
	ctx := t.Context()
	_, st, _ := newValuationRunner(t)
	now := time.Date(2024, 11, 1, 17, 0, 0, 0, ds.Shanghai)
	h := NewHomeMarket(st)
	h.now = func() time.Time { return now }
	if err := st.SaveNames(ctx, map[string]string{"600519": "测试"}, now); err != nil {
		t.Fatal(err)
	}
	mv := 1200.0
	land := func() {
		if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2024-11-01", TotalMV: &mv}}}); err != nil {
			t.Fatal(err)
		}
	}
	land()
	h.snap = &HomeMarketSnapshot{Day: "2024-11-01", AsOf: now}
	h.summarize(ctx, h.snap, []tdx.ListQuote{{Code: "600519", Price: 12, PreClose: 10, Amount: 1}})
	first := h.snap.Version()
	mv = 2400
	land()
	h.CapsUpdated()
	h.fillBases(ctx)
	if h.snap.Version() == first || h.snap.Stocks["600519"].TotalMV != 2400 {
		t.Fatalf("同日更正应刷新完整快照 %v %+v", h.snap.Version(), h.snap.Stocks)
	}
}

func TestHomeMarketShareWriteRefreshesCaps(t *testing.T) {
	ctx := t.Context()
	_, st, _ := newValuationRunner(t)
	now := time.Date(2024, 11, 1, 14, 0, 0, 0, ds.Shanghai)
	h := NewHomeMarket(st)
	h.now = func() time.Time { return now }
	mv := 1000.0
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2024-10-31", TotalMV: &mv}}}); err != nil {
		t.Fatal(err)
	}
	h.snap = &HomeMarketSnapshot{Day: "2024-11-01", AsOf: now}
	h.summarize(ctx, h.snap, []tdx.ListQuote{{Code: "600519", Price: 5, PreClose: 5, Amount: 1}})
	first := h.snap.Version()
	if got := h.snap.Stocks["600519"].TotalMV; got != 0 {
		t.Errorf("昨收减半、无送转记录时不应给出市值 %v", got)
	}
	if err := st.SaveShareChanges(ctx, map[string][]ds.ShareChange{"600519": {{Date: "2024-11-01", Bonus: 1}}}); err != nil {
		t.Fatal(err)
	}
	h.fillBases(ctx)
	if h.snap.Version() == first || h.snap.Stocks["600519"].TotalMV != 1000 {
		t.Fatalf("补录送转后仍沿用旧值 %+v", h.snap.Stocks)
	}
}

type brokenScanClient struct {
	fakeScanClient
	errors []error
}

func (f *brokenScanClient) ListPage(start, count uint16) ([]tdx.ListQuote, error) {
	f.calls = append(f.calls, start)
	if i := len(f.calls) - 1; i < len(f.errors) && f.errors[i] != nil {
		return nil, f.errors[i]
	}
	all := slices.Concat(f.pages...)
	if int(start) >= len(all) {
		return nil, nil
	}
	return all[start:min(int(start)+int(count), len(all))], nil
}

func TestHomeScanRetriesOnlyBrokenPage(t *testing.T) {
	for _, tc := range []struct {
		name string
		errs []error
		want []uint16
		ok   bool
	}{
		{"池空", []error{nil, errors.New("no available connection")}, []uint16{0, 80, 79, 159}, true},
		{"读取超时", []error{os.ErrDeadlineExceeded}, []uint16{0, 0, 80, 160}, true},
		{"一轮只换一次", []error{io.EOF, nil, io.EOF}, []uint16{0, 0, 80}, false},
		{"内容错误", []error{errors.New("bad code")}, []uint16{0}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &brokenScanClient{errors: tc.errs}
			c.pages = [][]tdx.ListQuote{fullPage(tdx.MarketSH, 0), fullPage(tdx.MarketSH, 100), fullPage(tdx.MarketSH, 200)[:3]}
			h := NewHomeMarket(nil)
			h.gap = 0
			if tc.errs[0] == nil {
				h.snap = &HomeMarketSnapshot{}
				h.snap.Stocks, h.snap.Breadth = SummarizeMarket(slices.Concat(c.pages...), nil, "2026-12-30")
			}
			got, err := h.scan(t.Context(), c)
			if (err == nil) != tc.ok || !slices.Equal(c.calls, tc.want) || tc.ok && (got.Pages != 3 || len(got.Stocks) != 163) {
				t.Fatalf("requests=%v err=%v", c.calls, err)
			}
		})
	}
}

type switchedScanClient struct {
	brokenScanClient
	replacement []tdx.ListQuote
}

func (f *switchedScanClient) ListPage(start, count uint16) ([]tdx.ListQuote, error) {
	if len(f.calls) == 2 {
		f.pages = [][]tdx.ListQuote{f.replacement}
	}
	return f.brokenScanClient.ListPage(start, count)
}

func TestHomeScanRejectsIncompleteSwitch(t *testing.T) {
	list := slices.Concat(fullPage(tdx.MarketSH, 0), fullPage(tdx.MarketSH, 100), fullPage(tdx.MarketSH, 200)[:5])
	for _, tc := range []struct {
		name  string
		next  []tdx.ListQuote
		limit int
	}{
		{"错位", list[1:], 120},
		{"空页", nil, 120},
		{"只有重叠行", list[:80], 120},
		{"中途短页", list[:85], 120},
		{"下一页截断", list[:161], 120},
		{"换站计入请求上限", list, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHomeMarket(nil)
			h.gap, h.maxPages = 0, tc.limit
			h.logf = func(string, ...any) {}
			old := &HomeMarketSnapshot{}
			old.Stocks, old.Breadth = SummarizeMarket(list, nil, "2026-12-30")
			h.snap = old
			c := &switchedScanClient{replacement: tc.next}
			c.pages = [][]tdx.ListQuote{list}
			c.errors = []error{nil, io.EOF}
			h.SetNewClient(func() tdx.MarketScanClient { return c })
			h.ScanNow(t.Context())
			if got := h.Status(); got.Snapshot != old || got.LastError == "" || len(c.calls) > tc.limit {
				t.Fatalf("换站后不能发布残缺快照：calls=%v error=%q", c.calls, got.LastError)
			}
		})
	}
}

func TestHomeScanNoBaselineRequiresSingleServer(t *testing.T) {
	list := slices.Concat(fullPage(tdx.MarketSH, 0), fullPage(tdx.MarketSH, 100), fullPage(tdx.MarketSH, 200)[:5])
	h := NewHomeMarket(nil)
	h.gap = 0
	h.logf = func(string, ...any) {}
	c := &switchedScanClient{replacement: list[:161]} // 重叠代码和续取页都正确，下一页才提前结束。
	c.pages = [][]tdx.ListQuote{list}
	c.errors = []error{nil, io.EOF}
	h.SetNewClient(func() tdx.MarketScanClient { return c })
	h.ScanNow(t.Context())
	if got := h.Status(); got.Snapshot != nil || got.LastError == "" {
		t.Errorf("无旧清单时不能缓存跨站拼接行情：%v", c.calls)
	}
	// 首次请求就失败，换站从零开始，短页也来自同一台服务器。
	h = NewHomeMarket(nil)
	h.gap = 0
	f := &brokenScanClient{errors: []error{io.EOF}}
	f.pages = [][]tdx.ListQuote{list[:12]}
	h.SetNewClient(func() tdx.MarketScanClient { return f })
	h.ScanNow(t.Context())
	if got := h.Status(); got.Snapshot == nil || len(got.Snapshot.Stocks) != 12 || !slices.Equal(f.calls, []uint16{0, 0}) {
		t.Errorf("从零换站应能发布单站结果：calls=%v err=%q", f.calls, got.LastError)
	}
}
