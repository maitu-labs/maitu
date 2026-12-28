package job

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeUSSource 是内存里的假 market_source（U1 的口径：指数不带 ^、maxBatch、session=closed）。
type fakeUSSource struct {
	ds.MarketSource
	mu        sync.Mutex
	batch     int
	skipFirst string
	quoteReqs [][]string
	barReqs   []string // symbol|from|to
	noCal     bool
	failBars  map[string]bool
	hint      int
	session   string
	items     map[string]ds.Quote // 有这一只时按它返回报价
	failActs  bool
	gate      chan struct{}      // 非 nil 时 DailyBars 等它关闭再返回（模拟慢请求）
	vols      map[string]float64 // 设了就按它返回 [from, to] 内各日的日线（成交量取这里的值），模拟上游当天成交量逐步补齐
	// v8-G2：估值快照（us_valuation_test.go）。fundErr 非 nil 时 Fundamentals 返回它；fundReqs 记下每批请求
	fundErr  error
	fundReqs [][]string
}

func (f *fakeUSSource) Name() string      { return "fake-us" }
func (f *fakeUSSource) Markets() []string { return []string{"US"} }
func (f *fakeUSSource) MaxBatch() int     { return f.batch }

func (f *fakeUSSource) Meta(context.Context, string) (ds.MarketMeta, error) {
	return ds.MarketMeta{Market: "US", Timezone: "America/New_York", Currency: "USD", LotSize: 1, LimitRule: "none", SameDayExit: true,
		ColorConvention: "green_up", DataLicense: "非交易所授权数据",
		Sessions: []ds.MarketSession{{Name: "regular", Open: "09:30", Close: "16:00"}}}, nil
}

func (f *fakeUSSource) Calendar(_ context.Context, _, from, to string) ([]ds.MarketDay, error) {
	if f.noCal {
		return nil, ds.ErrNotSupported
	}
	// 插件说 12 月 24 日 12:00 提前收盘（和规则的 13:00 不同），以插件为准
	return []ds.MarketDay{{Date: "2026-12-24", Open: true, EarlyClose: "12:00", Note: "平安夜"}}, nil
}

func (f *fakeUSSource) ListSecurities(_ context.Context, _, cursor string) ([]ds.Security, string, error) {
	if cursor == "" {
		return []ds.Security{{Symbol: "AAPL", NameCn: "苹果", NameEn: "Apple Inc.", Type: "stock", Exchange: "NASDAQ"}, {Symbol: "^BAD", Type: "index"}}, "p2", nil
	}
	return []ds.Security{{Symbol: "SPX", NameCn: "标普500", Type: "index", Exchange: "INDEX"}}, "", nil
}

func (f *fakeUSSource) Quotes(_ context.Context, _ string, symbols []string) (ds.QuoteSnapshot, error) {
	f.mu.Lock()
	if len(f.quoteReqs) == 0 && f.skipFirst != "" {
		symbols = slices.DeleteFunc(slices.Clone(symbols), func(sym string) bool { return sym == f.skipFirst })
	}
	f.quoteReqs = append(f.quoteReqs, slices.Clone(symbols))
	f.mu.Unlock()
	items := make([]ds.Quote, 0, len(symbols))
	for i, s := range symbols {
		if q, ok := f.items[s]; ok {
			items = append(items, q)
			continue
		}
		items = append(items, ds.Quote{Symbol: s, Price: 110 + float64(i), PrevClose: 100, TS: time.Date(2026, 12, 17, 20, 59, 0, 0, time.UTC).UnixMilli(), Session: f.session})
	}
	return ds.QuoteSnapshot{PollHintSec: f.hint, Items: items}, nil
}

func (f *fakeUSSource) DailyBars(ctx context.Context, _, symbol, from, to, adjust string) ([]ds.MarketDailyBar, error) {
	f.mu.Lock()
	f.barReqs = append(f.barReqs, symbol+"|"+from+"|"+to)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.failBars[symbol] {
		return nil, context.DeadlineExceeded
	}
	if f.vols != nil {
		var out []ds.MarketDailyBar
		for d, v := range f.vols {
			if d >= from && d <= to {
				out = append(out, ds.MarketDailyBar{Date: d, Open: 10, High: 11, Low: 9, Close: 10.5, Volume: v})
			}
		}
		slices.SortFunc(out, func(a, b ds.MarketDailyBar) int { return strings.Compare(a.Date, b.Date) })
		return out, nil
	}
	return []ds.MarketDailyBar{{Date: "2026-12-16", Open: 10, High: 11, Low: 9, Close: 10.5, Volume: 100}, {Date: to, Open: 10.5, High: 12, Low: 10, Close: 11, Volume: 100}}, nil
}

func (f *fakeUSSource) Actions(context.Context, string, string, string) ([]ds.CorporateAction, error) {
	if f.failActs {
		return nil, context.DeadlineExceeded
	}
	return []ds.CorporateAction{{ExDate: "2026-11-10", CashDiv: 0.26}}, nil
}

func newUSTest(t *testing.T, now time.Time) (*USMarket, *fakeUSSource, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := &fakeUSSource{batch: 2, hint: 15, session: "closed", failBars: map[string]bool{}}
	u := NewUSMarket(st, ds.Env{})
	u.now = func() time.Time { return now }
	u.pace = time.Millisecond
	u.logf = t.Logf
	u.source = func() (ds.MarketSource, string, bool) { return src, "fake-us", true }
	return u, src, st
}

func TestUSMarketSyncOnce(t *testing.T) {
	// 北京 2026-12-18 08:00 = 美东 12-17 19:00：已定稿 12-17，不在交易时段
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	if err := st.WatchStock(ctx, store.SecUS, "TSLA", now); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMarketCalendar(ctx, "US", []ds.MarketDay{{Date: "2026-12-31", Open: false, Note: "临时休市"}}, store.MarketCalendarManual, now); err != nil {
		t.Fatal(err)
	}
	did := u.RunOnce(ctx)
	if !slices.Equal(did, []string{"calendar", "list:2", "bars"}) {
		t.Fatalf("第一轮应同步日历、清单、日线：%v", did)
	}
	// 日历：规则 + 插件覆盖（实际钟点 12:00）+ 手动补录不被覆盖
	if d := u.Day(ctx, "2026-12-24"); !d.Open || d.EarlyClose != "12:00" {
		t.Fatalf("插件日历应覆盖规则：%+v", d)
	}
	if d := u.Day(ctx, "2026-12-25"); d.Open || d.Note != "圣诞节" {
		t.Fatalf("规则日历：%+v", d)
	}
	if d := u.Day(ctx, "2026-12-31"); d.Open || d.Note != "临时休市" {
		t.Fatalf("手动补录被覆盖：%+v", d)
	}
	if st := u.Status(ctx); !st.Installed || st.DataLicense != "非交易所授权数据" || st.MetaDiffs != nil || st.LastSync != "2026-12-17" {
		t.Fatalf("状态 = %+v", st)
	}
	// 清单：不合法代码跳过
	if _, ok, _ := st.IntlSecurity(ctx, "US", "SPX"); !ok {
		t.Fatal("指数应入清单")
	}
	// 日线：自选在前，再是小卡默认标的；日期按美东定稿日 12-17，不换算成北京 12-18
	if len(src.barReqs) != 1+len(USOvernightSymbols()) || src.barReqs[0] != "TSLA|2023-12-13|2026-12-17" {
		t.Fatalf("日线请求 = %v", src.barReqs[:min(3, len(src.barReqs))])
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "TSLA"); last != "2026-12-17" {
		t.Fatalf("最后一根应是美东 12-17：%q", last)
	}
	if acts, _ := st.IntlActions(ctx, "US", "TSLA"); len(acts) != 1 {
		t.Fatalf("分红应入库：%+v", acts)
	}
	// A 股表不受影响
	if bars, _ := st.StockBars(ctx, "TSLA", ""); len(bars) != 0 {
		t.Fatalf("stock_bar 不应出现美股：%+v", bars)
	}
	// 同一天不重复同步
	if did := u.RunOnce(ctx); did != nil {
		t.Fatalf("同一天第二轮不应再同步：%v", did)
	}
}

func TestUSMarketSyncDefersDuringSessionAndRetries(t *testing.T) {
	// 北京 12-17 23:00 = 美东 10:00 盘中
	now := time.Date(2026, 12, 17, 23, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	// 从没同步过：刚装上插件，盘中也立即做一次
	if did := u.RunOnce(ctx); len(did) != 3 {
		t.Fatalf("首次应立即同步：%v", did)
	}
	// 第二天盘中：已有记录，排到盘后
	now = now.Add(24 * time.Hour)
	u.now = func() time.Time { return now }
	if did := u.RunOnce(ctx); did != nil {
		t.Fatalf("盘中不应再同步：%v", did)
	}
	// 全部日线失败：不算完成，下轮重试
	now = time.Date(2026, 12, 19, 8, 0, 0, 0, ds.Shanghai)
	for _, s := range USOvernightSymbols() {
		src.failBars[s] = true
	}
	if did := u.RunOnce(ctx); slices.Contains(did, "bars") {
		t.Fatalf("全部失败不应标记完成：%v", did)
	}
	if done, _ := st.Setting(ctx, settingUSBarsDone); done != "2026-12-16" {
		t.Fatalf("完成标记不应前移：%q", done)
	}
	if u.Status(ctx).SyncError == "" {
		t.Fatal("失败应写进状态")
	}
	// 失败后退避 10 分钟：每分钟的检查不会立刻重试
	src.failBars = map[string]bool{}
	if did := u.RunOnce(ctx); did != nil {
		t.Fatalf("退避期内不应重试：%v", did)
	}
	// 个别失败（插件限流、超时）：也不写完成标记，下一拍只补没取到的，已经是最新的不再请求
	now = now.Add(11 * time.Minute)
	src.failBars = map[string]bool{"SOX": true}
	if did := u.RunOnce(ctx); slices.Contains(did, "bars") {
		t.Fatalf("有没取到的不应标记完成：%v", did)
	}
	now = now.Add(11 * time.Minute)
	src.failBars = map[string]bool{}
	src.barReqs = nil
	if did := u.RunOnce(ctx); !slices.Contains(did, "bars") {
		t.Fatalf("补齐后应标记完成：%v", did)
	}
	if len(src.barReqs) != 1 || !strings.HasPrefix(src.barReqs[0], "SOX|") {
		t.Fatalf("只应补没取到的 SOX：%v", src.barReqs)
	}
	if done, _ := st.Setting(ctx, settingUSBarsDone); done != "2026-12-18" {
		t.Fatalf("完成标记 = %q", done)
	}
}

func TestUSMarketWithoutCalendarCapabilityUsesRules(t *testing.T) {
	u, src, _ := newUSTest(t, time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai))
	src.noCal = true
	u.RunOnce(t.Context())
	if d := u.Day(t.Context(), "2026-12-24"); !d.Open || d.EarlyClose != "13:00" {
		t.Fatalf("没有插件日历时按规则 13:00：%+v", d)
	}
}

func TestUSMarketQuotesBatchAndCache(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, _ := newUSTest(t, now)
	u.now = func() time.Time { return now }
	ctx := t.Context()
	got, hint, err := u.Quotes(ctx, []string{"AAPL", "NVDA", "TSLA", "AAPL", "QQQ", "SPX"})
	if err != nil || len(got) != 5 || hint != 15 {
		t.Fatalf("got=%v hint=%d err=%v", got, hint, err)
	}
	if len(src.quoteReqs) != 3 || len(src.quoteReqs[0]) != 2 {
		t.Fatalf("应按 maxBatch=2 分 3 批：%v", src.quoteReqs)
	}
	q := got["AAPL"]
	if q.Change != 10 || q.Pct != 10 || q.Date != "2026-12-17" || q.Session != "closed" {
		t.Fatalf("报价换算：%+v", q)
	}
	// 休市时缓存 60 秒
	if _, _, err := u.Quotes(ctx, []string{"AAPL", "SPX"}); err != nil || len(src.quoteReqs) != 3 {
		t.Fatalf("应命中缓存：%v %v", src.quoteReqs, err)
	}
	now = now.Add(2 * time.Minute)
	if _, _, err := u.Quotes(ctx, []string{"AAPL"}); err != nil || len(src.quoteReqs) != 4 {
		t.Fatalf("过期后应重新取：%v", src.quoteReqs)
	}
	u.source = func() (ds.MarketSource, string, bool) { return nil, "", false }
	if _, _, err := u.Quotes(ctx, []string{"AAPL"}); err != ErrUSNotInstalled {
		t.Fatalf("没装插件：%v", err)
	}
}

func TestUSMarketLastSession(t *testing.T) {
	u, _, _ := newUSTest(t, time.Now())
	ctx := t.Context()
	cases := []struct {
		now   time.Time
		date  string
		close time.Time
	}{
		// 周六早上：上一场是美东周五（12-18），北京 12-19 05:00 收盘
		{time.Date(2026, 12, 19, 9, 0, 0, 0, ds.Shanghai), "2026-12-18", time.Date(2026, 12, 19, 5, 0, 0, 0, ds.Shanghai)},
		// 盘中：上一场是前一天
		{time.Date(2026, 12, 17, 23, 0, 0, 0, ds.Shanghai), "2026-12-16", time.Date(2026, 12, 17, 5, 0, 0, 0, ds.Shanghai)},
		// 感恩节次日 13:00 提前收盘 = 北京 02:00
		{time.Date(2026, 11, 28, 3, 0, 0, 0, ds.Shanghai), "2026-11-27", time.Date(2026, 11, 28, 2, 0, 0, 0, ds.Shanghai)},
		// 夏令时：北京 04:00 收盘
		{time.Date(2026, 6, 18, 4, 30, 0, 0, ds.Shanghai), "2026-06-17", time.Date(2026, 6, 18, 4, 0, 0, 0, ds.Shanghai)},
	}
	for _, c := range cases {
		date, closeAt, ok := u.LastSession(ctx, c.now)
		if !ok || date != c.date || !closeAt.Equal(c.close) {
			t.Errorf("%s：%s %s %v", c.now, date, closeAt.In(ds.Shanghai), ok)
		}
	}
}

func TestUSQuoteTopicPolling(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai) // 休市：只给新主题补一帧
	u, src, _ := newUSTest(t, now)
	var aCalls int
	h := NewLiveQuoteHub(nil, func(context.Context, string, string) (any, error) { aCalls++; return nil, nil }, func() bool { return true })
	t.Cleanup(h.Close)
	h.SetUSMarket(u)
	ch, stop := h.Subscribe("us:quote:AAPL", "us:quote:NVDA")
	seen := map[string]bool{}
	timeout := time.After(5 * time.Second)
	for len(seen) < 2 {
		select {
		case ev := <-ch:
			if ev.Type != USQuoteEvent {
				t.Fatalf("事件类型 %s", ev.Type)
			}
			seen[ev.Data.(USQuote).Symbol] = true
		case <-timeout:
			t.Fatalf("没收到美股报价：%v", seen)
		}
	}
	// 新订阅的主题立即补首帧（不等 300 秒）
	ch2, stop2 := h.Subscribe("us:quote:TSLA")
	select {
	case ev := <-ch2:
		if ev.Data.(USQuote).Symbol != "TSLA" {
			t.Fatalf("首帧 = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("新主题没有首帧")
	}
	stop()
	stop2()
	h.mu.Lock()
	running := h.usCancel != nil
	h.mu.Unlock()
	if running {
		t.Fatal("最后一个美股主题退订后应停止轮询")
	}
	if aCalls != 0 {
		t.Fatal("美股主题不应触发 A 股报价轮询")
	}
	src.mu.Lock()
	calls := len(src.quoteReqs)
	src.mu.Unlock()
	if calls == 0 {
		t.Fatal("应调用插件 quotes.snapshot")
	}
}

func TestMergeActionsSameDay(t *testing.T) {
	got := mergeActions([]ds.CorporateAction{{ExDate: "2024-06-10", Split: 10}, {ExDate: "2024-06-10", CashDiv: 0.01}, {ExDate: "2024-03-05", CashDiv: 0.04}})
	if len(got) != 2 || got[0].SplitRatio != 10 || got[0].CashDiv != 0.01 || got[1].ExDate != "2024-03-05" || got[1].SplitRatio != 0 {
		t.Fatalf("同一天的拆股与分红应合成一行：%+v", got)
	}
}

// 插件永远取不到的代码（例如自选里一只插件不认的）：同一定稿日重试 3 轮后照常写完成，没取到的留在同步状态里。
func TestUSMarketBarsGiveUpAfterRounds(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	u.now = func() time.Time { return now }
	ctx := t.Context()
	src.failBars["SOX"] = true
	for round := 1; round <= 2; round++ {
		if did := u.RunOnce(ctx); slices.Contains(did, "bars") {
			t.Fatalf("第 %d 轮不应写完成：%v", round, did)
		}
		now = now.Add(11 * time.Minute)
	}
	if did := u.RunOnce(ctx); !slices.Contains(did, "bars") {
		t.Fatalf("第 3 轮应照常写完成：%v", did)
	}
	if done, _ := st.Setting(ctx, settingUSBarsDone); done != "2026-12-17" {
		t.Fatalf("完成标记 = %q", done)
	}
	if e := u.Status(ctx).SyncError; !strings.Contains(e, "SOX") {
		t.Fatalf("没取到的应留在同步状态里：%q", e)
	}
}

// 插件日历这次取不到时什么都不写：不让规则把上次插件给的特殊收盘盖掉。
func TestUSMarketCalendarKeepsPluginDaysWhenPluginFails(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, _ := newUSTest(t, now)
	ctx := t.Context()
	if err := u.SyncCalendar(ctx, src, "fake-us"); err != nil {
		t.Fatal(err)
	}
	failing := &failingCalendar{fakeUSSource: src}
	if err := u.SyncCalendar(ctx, failing, "fake-us"); err == nil {
		t.Fatal("插件日历失败应报错")
	}
	if d := u.Day(ctx, "2026-12-24"); d.EarlyClose != "12:00" {
		t.Fatalf("插件给的 12:00 被规则盖掉了：%+v", d)
	}
}

type failingCalendar struct{ *fakeUSSource }

func (f *failingCalendar) Calendar(context.Context, string, string, string) ([]ds.MarketDay, error) {
	return nil, context.DeadlineExceeded
}

// 拆股与日线一起落库：公司行动取不到时整只不写日线（下一轮重试），免得新日线配上缺了拆股的记录、前复权后出现假暴跌。
func TestUSFetchBarsNeedsActions(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	src.failActs = true
	if err := u.fetchBars(ctx, src, "fake-us", "NVDA", "2026-12-17"); err == nil {
		t.Fatal("公司行动取不到应报错")
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "NVDA"); last != "" {
		t.Fatalf("公司行动取不到时不应写日线：%q", last)
	}
	src.failActs = false
	if err := u.fetchBars(ctx, src, "fake-us", "NVDA", "2026-12-17"); err != nil {
		t.Fatal(err)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "NVDA"); last != "2026-12-17" {
		t.Fatalf("重试后应写入：%q", last)
	}
}

// 看盘页日 K 与读盘同时打开：第二个调用等第一个补完再返回，读到的是补完之后的日线；只向插件请求一次。
func TestUSEnsureBarsWaitsForInflight(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	src.gate = make(chan struct{})
	first := make(chan error, 1)
	go func() { first <- u.EnsureBars(ctx, "NVDA") }()
	for { // 等第一个调用进入插件请求
		src.mu.Lock()
		n := len(src.barReqs)
		src.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second := make(chan error, 1)
	go func() { second <- u.EnsureBars(ctx, "NVDA") }()
	select {
	case err := <-second:
		t.Fatalf("第二个调用不应在补完之前返回：%v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(src.gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "NVDA"); last != "2026-12-17" {
		t.Fatalf("第二个调用返回时应已补完：%q", last)
	}
	if len(src.barReqs) != 1 {
		t.Fatalf("只应请求一次：%v", src.barReqs)
	}
}

// 按需补日线失败：等待期间返回上一次的失败原因（页面不显示空图），1 分钟后可以再试；成功后 10 分钟内不再取。
func TestUSEnsureBarsSurfacesFailure(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	u.now = func() time.Time { return now }
	ctx := t.Context()
	src.failBars["NVDA"] = true
	if err := u.EnsureBars(ctx, "NVDA"); err == nil {
		t.Fatal("第一次取失败应报错")
	}
	src.failBars = map[string]bool{}
	if err := u.EnsureBars(ctx, "NVDA"); err == nil {
		t.Fatal("等待期间应返回上一次的失败原因，而不是 nil")
	}
	now = now.Add(61 * time.Second)
	if err := u.EnsureBars(ctx, "NVDA"); err != nil {
		t.Fatalf("1 分钟后应重试成功：%v", err)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "NVDA"); last != "2026-12-17" {
		t.Fatalf("重试后应写入：%q", last)
	}
	src.mu.Lock()
	n := len(src.barReqs)
	src.mu.Unlock()
	now = now.Add(5 * time.Minute)
	if err := u.EnsureBars(ctx, "NVDA"); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.barReqs) != n {
		t.Fatal("已是最新时不应再取")
	}
}

// 当天日线的成交量收盘后约 30 分钟才补齐：美东 17:00 前的同步不取当天那根；定稿后取到的若仍被上游修正，
// 下一个交易日的同步会重取最近 7 天并覆盖。
func TestUSDailyVolumeSettles(t *testing.T) {
	// 北京 12-18 05:45 = 美东 12-17 16:45：已收盘，但当天成交量可能还不全
	now := time.Date(2026, 12, 18, 5, 45, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	u.now = func() time.Time { return now }
	ctx := t.Context()
	if err := st.WatchStock(ctx, store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	src.vols = map[string]float64{"2026-12-15": 6.0e7, "2026-12-16": 5.9e7, "2026-12-17": 5.47e7}
	bars := func() map[string]float64 {
		rows, err := st.IntlBars(ctx, "US", "AAPL", "", "")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, b := range rows {
			out[b.Date] = b.Volume
		}
		return out
	}
	u.RunOnce(ctx)
	if v, ok := bars()["2026-12-17"]; ok {
		t.Fatalf("美东 17:00 前不应写入当天日线（成交量未补齐）：%v", v)
	}
	if done, _ := st.Setting(ctx, settingUSBarsDone); done != "2026-12-16" {
		t.Fatalf("17:00 前只同步到前一个交易日：%q", done)
	}
	// 美东 17:05 定稿后同步：取到当天这根
	now = time.Date(2026, 12, 18, 6, 5, 0, 0, ds.Shanghai)
	src.vols["2026-12-17"] = 6.1e7
	u.RunOnce(ctx)
	if v := bars()["2026-12-17"]; v != 6.1e7 {
		t.Fatalf("定稿后应写入当天日线：%v", v)
	}
	// 上游之后又修正了当天的量：下一个交易日的同步重取最近几天并覆盖
	src.vols["2026-12-17"] = 6.164e7
	src.vols["2026-12-18"] = 5.0e7
	now = time.Date(2026, 12, 19, 6, 5, 0, 0, ds.Shanghai)
	u.RunOnce(ctx)
	if got := bars(); got["2026-12-17"] != 6.164e7 || got["2026-12-18"] != 5.0e7 {
		t.Fatalf("下一个交易日的同步应覆盖前几天：%v", got)
	}
}

// v5 W4：没有启用的美股插件时 Installed=false；PluginState 区分“装了但停用”和“没装”，前端据此提示去插件页启用。
func TestUSMarketStatusSaysDisabledVersusMissing(t *testing.T) {
	u := NewUSMarket(nil, ds.Env{})
	u.source = func() (ds.MarketSource, string, bool) { return nil, "", false }
	u.state = func() (string, string) { return "us-market", ds.MarketSourceDisabled }
	if st := u.Status(t.Context()); st.Installed || st.PluginState != ds.MarketSourceDisabled || st.Source != "us-market" {
		t.Fatalf("disabled: %+v", st)
	}
	u.state = func() (string, string) { return "", ds.MarketSourceMissing }
	if st := u.Status(t.Context()); st.Installed || st.PluginState != ds.MarketSourceMissing || st.Source != "" {
		t.Fatalf("missing: %+v", st)
	}
	var none *USMarket
	if st := none.Status(t.Context()); st.Installed || st.PluginState != ds.MarketSourceMissing {
		t.Fatalf("nil service: %+v", st)
	}
}

// Yahoo 分钟接口把标普500 的昨收给成再前一天的（12-24 实测）：本地有上一个开市日的收盘就用它，涨跌一起重算；不能确认时保留原值。
func TestUSIndexPrevCloseFromLocalBars(t *testing.T) {
	const wrong = 7349.16 // 12-21 的收盘
	et := func(day, h, m int) time.Time {
		return time.Date(2026, 12, day, h, m, 0, 0, time.FixedZone("EST", -5*3600))
	}
	bars := map[string]float64{"2026-12-18": 7301.33, "2026-12-21": 7349.16, "2026-12-22": 7318.07, "2026-12-23": 7378.44, "2026-12-24": 7390}
	upTo := func(last string, skip ...string) []store.IntlBar {
		var out []store.IntlBar
		for d, c := range bars {
			if d <= last && !slices.Contains(skip, d) {
				out = append(out, store.IntlBar{Date: d, Close: c})
			}
		}
		return out
	}
	for _, c := range []struct {
		name, symbol, session string
		now, ts               time.Time
		price, prev           float64
		local                 []store.IntlBar
		want                  float64 // 期望的昨收
	}{
		{"盘前（报价是上一场收盘）", "SPX", "closed", et(24, 9, 20), et(23, 16, 0), 7378.44, wrong, upTo("2026-12-23"), 7318.07},
		{"盘中（昨收是上一场）", "SPX", "regular", et(23, 11, 0), et(23, 11, 0), 7360, wrong, upTo("2026-12-22"), 7318.07},
		{"盘后，当天那根还没同步", "SPX", "closed", et(23, 16, 30), et(23, 16, 0), 7378.44, wrong, upTo("2026-12-22"), 7318.07},
		{"周末看周五：昨收是周四", "DJI", "closed", et(20, 12, 0), et(18, 16, 0), 7301.33, 7000, []store.IntlBar{{Date: "2026-12-17", Close: 7196.6}, {Date: "2026-12-18", Close: 7301.33}}, 7196.6},
		{"圣诞休市后的周一：昨收是平安夜", "SPX", "regular", et(28, 11, 0), et(28, 11, 0), 7400, 7378.44, upTo("2026-12-24"), 7390},
		{"本来就对，小数位数不同", "SPX", "regular", et(23, 11, 0), et(23, 11, 0), 7360, 7318.0698, upTo("2026-12-22"), 7318.0698},
		{"本地落后一天", "SPX", "regular", et(23, 11, 0), et(23, 11, 0), 7360, wrong, upTo("2026-12-21"), wrong},
		{"本地缺上一场那一天", "SPX", "closed", et(24, 9, 20), et(23, 16, 0), 7378.44, wrong, upTo("2026-12-23", "2026-12-22"), wrong},
		{"上一场还没定稿的那根不能用", "SPX", "regular", et(23, 11, 0), et(24, 9, 31), 7360, wrong, upTo("2026-12-23"), wrong},
		{"个股不改（有拆股）", "AAPL", "regular", et(23, 11, 0), et(23, 11, 0), 100, 50, []store.IntlBar{{Date: "2026-12-22", Close: 200}}, 50},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, src, st := newUSTest(t, c.now)
			if _, err := st.UpsertIntlBars(t.Context(), USMarketID, c.symbol, "test", c.local); err != nil {
				t.Fatal(err)
			}
			src.items = map[string]ds.Quote{c.symbol: {Symbol: c.symbol, Price: c.price, PrevClose: c.prev, TS: c.ts.UnixMilli(), Session: c.session}}
			got, _, err := u.Quotes(t.Context(), []string{c.symbol})
			if err != nil {
				t.Fatal(err)
			}
			q := got[c.symbol]
			if q.PrevClose != c.want || math.Abs(q.Change-(c.price-c.want)) > 1e-9 || math.Abs(q.Pct-(c.price/c.want-1)*100) > 1e-9 {
				t.Fatalf("昨收应为 %v：%+v", c.want, q)
			}
			if again, _, _ := u.Quotes(t.Context(), []string{c.symbol}); again[c.symbol] != q {
				t.Fatalf("缓存里也应是改过的：%+v", again[c.symbol])
			}
		})
	}
}

func TestUSPrevCloseSwitchSource(t *testing.T) {
	now := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	u, src, st := newUSTest(t, now)
	u.now = func() time.Time { return now }
	ctx := t.Context()
	const date = "2026-12-28"
	for _, sym := range []string{"TSM", "AAPL", "QQQ"} {
		if _, err := st.UpsertIntlBars(ctx, USMarketID, sym, "test", []store.IntlBar{{Date: "2026-12-24", Close: 348.11}}); err != nil {
			t.Fatal(err)
		}
	}
	for sym, a := range map[string]store.IntlAction{
		"TSM":  {ExDate: "2026-12-23", CashDiv: 1},
		"QQQ":  {ExDate: date, CashDiv: 1},
		"AAPL": {ExDate: date, SplitRatio: 4},
	} {
		if _, err := st.UpsertIntlActions(ctx, USMarketID, sym, "test", []store.IntlAction{a}); err != nil {
			t.Fatal(err)
		}
	}
	src.items = map[string]ds.Quote{}
	for sym, prev := range map[string]float64{"TSM": 348.22, "AAPL": 87, "QQQ": 347.11, "JPM": 311} {
		src.items[sym] = ds.Quote{Symbol: sym, Source: "yahoo", Price: 343.19, PrevClose: prev, TS: now.UnixMilli(), Session: "regular"}
	}
	one, _, err := u.Quotes(ctx, []string{"TSM"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(15 * time.Second)
	q := src.items["TSM"]
	q.Source, q.PrevClose = "tencent", 348.11
	src.items["TSM"] = q
	batch, _, err := u.Quotes(ctx, []string{"TSM", "QQQ", "AAPL", "JPM"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := one["TSM"], batch["TSM"]
	if a.Source == b.Source || a.PrevClose != 348.11 || a.PrevClose != b.PrevClose || a.Pct != b.Pct || math.Abs(a.Change+4.92) > 1e-8 {
		t.Fatalf("换源前后昨收与涨跌应一致：%+v %+v", a, b)
	}
	if batch["AAPL"].PrevClose != 87 || batch["QQQ"].PrevClose != 347.11 || batch["JPM"].PrevClose != 311 {
		t.Fatalf("拆股、除息、缺日线应保留源昨收：%+v", batch)
	}
}

// 收盘后 10 分钟内仍取全部在看的股票：页面一直开着才会从“盘中”变成“已收盘”，之后只给新主题补首帧。
func TestUSQuotePollingAfterClose(t *testing.T) {
	et := time.FixedZone("EST", -5*3600)
	var clock atomic.Int64
	set := func(h, m int) { clock.Store(time.Date(2026, 12, 24, h, m, 0, 0, et).UnixMilli()) } // 平安夜 13:00 收盘
	set(12, 59)
	u, src, _ := newUSTest(t, time.Now())
	u.now = func() time.Time { return time.UnixMilli(clock.Load()) }
	h := NewLiveQuoteHub(nil, func(context.Context, string, string) (any, error) { return nil, nil }, func() bool { return true })
	t.Cleanup(h.Close)
	h.SetUSMarket(u)
	asked := func() []string {
		src.mu.Lock()
		defer src.mu.Unlock()
		return slices.Concat(src.quoteReqs...)
	}
	// 订阅新主题会叫醒轮询器：等它出现在请求里，返回这一轮请求了哪些
	round := func(sym string) []string {
		t.Helper()
		before := len(asked())
		_, stop := h.Subscribe(USQuoteTopicPrefix + sym)
		t.Cleanup(stop)
		for range 500 {
			if got := asked()[before:]; slices.Contains(got, sym) {
				time.Sleep(50 * time.Millisecond) // 分批请求的后几批
				return asked()[before:]
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s 没有请求", sym)
		return nil
	}
	round("AAPL")
	set(13, 2)
	if got := round("NVDA"); !slices.Contains(got, "AAPL") {
		t.Fatalf("刚收盘应再取已在看的：%v", got)
	}
	set(13, 20)
	if got := round("TSLA"); slices.Contains(got, "AAPL") || slices.Contains(got, "NVDA") {
		t.Fatalf("收盘 10 分钟后只补新主题：%v", got)
	}
}

func TestUSMissingFirstFrameAndResubscribe(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC).UnixMilli())
	u, src, _ := newUSTest(t, time.Now())
	u.now = func() time.Time { return time.UnixMilli(clock.Load()) }
	// 首批 NVDA 缺失，另一只股票能正常返回。
	src.skipFirst = "NVDA"
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer h.Close()
	h.SetUSMarket(u)
	next := func(ch <-chan LiveEvent, symbol string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev := <-ch:
				if q, ok := ev.Data.(USQuote); ok && q.Symbol == symbol {
					return
				}
			case <-deadline:
				t.Fatalf("%s 没有首帧", symbol)
			}
		}
	}
	ch, stop := h.Subscribe("us:quote:AAPL", "us:quote:NVDA")
	defer stop()
	next(ch, "AAPL")
	// 让 AAPL 缓存失效，唤醒轮询。只应再请求 NVDA 和新订阅的 TSLA。
	clock.Add((3 * time.Minute).Milliseconds())
	_, keep := h.Subscribe("us:quote:TSLA")
	defer keep()
	next(ch, "NVDA")
	src.mu.Lock()
	for _, batch := range src.quoteReqs[1:] {
		if slices.Contains(batch, "AAPL") {
			t.Errorf("不应重复取成功项: %v", batch)
		}
	}
	src.mu.Unlock()
	stop()
	again, cancel := h.Subscribe("us:quote:NVDA")
	defer cancel()
	next(again, "NVDA")
}

func TestUSBarsRequirePublishedFinal(t *testing.T) {
	u, src, st := newUSTest(t, time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai))
	src.vols = map[string]float64{}
	ctx := t.Context()
	u.RunOnce(ctx)
	if done, err := st.Setting(ctx, settingUSBarsDone); err != nil || done != "" {
		t.Errorf("empty response marked done %q %v", done, err)
	}
	src.vols["2026-12-16"] = 1
	if err := u.EnsureBars(ctx, "NVDA"); err == nil {
		t.Error("overlap alone counted as success")
	}
	src.vols["2026-12-17"] = 1
	now := u.now()
	u.now = func() time.Time { return now }
	now = now.Add(usEnsureFailRetry)
	requests := len(src.barReqs)
	if err := u.EnsureBars(ctx, "NVDA"); err == nil || len(src.barReqs) != requests {
		t.Error("retried unpublished data too soon")
	}
	now = now.Add(usEnsureRetry)
	if err := u.EnsureBars(ctx, "NVDA"); err != nil {
		t.Fatal(err)
	}
	if last, _ := st.IntlLastBarDate(ctx, USMarketID, "NVDA"); last != "2026-12-17" {
		t.Errorf("last=%q", last)
	}
}

func TestUSEnsureBarsCanceledLeader(t *testing.T) {
	u, src, st := newUSTest(t, time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai))
	src.gate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- u.EnsureBars(ctx, "NVDA") }()
	for {
		src.mu.Lock()
		started := len(src.barReqs) > 0
		src.mu.Unlock()
		if started {
			break
		}
		time.Sleep(time.Millisecond)
	}
	go func() { second <- u.EnsureBars(t.Context(), "NVDA") }()
	cancel()
	if err := <-first; err != context.Canceled {
		t.Fatalf("发起方离开：%v", err)
	}
	close(src.gate)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if last, _ := st.IntlLastBarDate(t.Context(), "US", "NVDA"); last != "2026-12-17" || len(src.barReqs) != 2 {
		t.Fatalf("取消不能让等待方读空日线或进入失败冷却：%v %s", src.barReqs, last)
	}
}

func TestUSPrevCloseTolerance(t *testing.T) {
	u, _, st := newUSTest(t, time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC))
	ctx := t.Context()
	const date = "2026-12-28"
	var quotes []USQuote
	for sym, prev := range map[string]float64{"AAPL": 10.01, "MSFT": 9.99, "TSM": 9.989, "QQQ": 10.011, "NVDA": 0, "KO": 9.999, "AXP": 10.001, "SPX": 8, "NDX": 10.0001} {
		if _, err := st.UpsertIntlBars(ctx, USMarketID, sym, "test", []store.IntlBar{{Date: "2026-12-24", Close: 10}}); err != nil {
			t.Fatal(err)
		}
		quotes = append(quotes, USQuote{Symbol: sym, Date: date, Price: 11, PrevClose: prev})
	}
	for sym, action := range map[string]store.IntlAction{
		"KO": {ExDate: date, CashDiv: 0.001}, "AXP": {ExDate: date, SplitRatio: 2}, "SPX": {ExDate: date, CashDiv: 1},
	} {
		if _, err := st.UpsertIntlActions(ctx, USMarketID, sym, "test", []store.IntlAction{action}); err != nil {
			t.Fatal(err)
		}
	}
	before := slices.Clone(quotes)
	u.fixPrevCloses(ctx, quotes)
	for i, q := range quotes {
		if slices.Contains([]string{"AAPL", "MSFT", "SPX"}, q.Symbol) {
			if q.PrevClose != 10 || q.Change != 1 {
				t.Errorf("应采用本地收盘：%+v", q)
			}
		} else if q != before[i] {
			t.Errorf("应原样保留：%+v -> %+v", before[i], q)
		}
	}
}

type overlappingUSQuotes struct {
	*fakeUSSource
	second  chan struct{}
	release chan struct{}
}

func (f *overlappingUSQuotes) Quotes(ctx context.Context, market string, syms []string) (ds.QuoteSnapshot, error) {
	if syms[0] == "MSFT" {
		close(f.second)
		select {
		case <-f.release:
		case <-ctx.Done():
			return ds.QuoteSnapshot{}, ctx.Err()
		}
	}
	return f.fakeUSSource.Quotes(ctx, market, syms)
}

func TestUSQuoteBatchKeepsNewerTrade(t *testing.T) {
	for _, same := range []bool{false, true} {
		now := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
		u, src, _ := newUSTest(t, now)
		src.batch = 1
		src.items = map[string]ds.Quote{"AAPL": {Symbol: "AAPL", TS: now.UnixMilli(), Price: 100}}
		f := &overlappingUSQuotes{src, make(chan struct{}), make(chan struct{})}
		u.source = func() (ds.MarketSource, string, bool) { return f, "fake-us", true }
		done := make(chan USQuote, 1)
		go func() {
			all, _, _ := u.Quotes(t.Context(), []string{"AAPL", "MSFT"})
			done <- all["AAPL"]
		}()
		<-f.second
		newer := src.items["AAPL"]
		newer.Price = 103
		want := 100.0 // 成交时间相同仍允许最后到达的修正。
		if !same {
			newer.TS++
			want = 103
		}
		src.items["AAPL"] = newer
		one, _, err := u.Quotes(t.Context(), []string{"AAPL"})
		close(f.release)
		batch := <-done
		cached, _, _ := u.Quotes(t.Context(), []string{"AAPL"})
		if err != nil || one["AAPL"].Price != 103 || batch.Price != want || cached["AAPL"].Price != want {
			t.Errorf("同一成交时间=%v，单次=%v 批量=%v 缓存=%v，期望 %v：%v", same, one["AAPL"].Price, batch.Price, cached["AAPL"].Price, want, err)
		}
	}
}

func TestUSQuoteFinalCloseWins(t *testing.T) {
	trade := time.Date(2026, 12, 28, 20, 59, 55, 0, time.UTC)
	now := trade
	u, src, _ := newUSTest(t, now)
	u.now = func() time.Time { return now }
	check := func(ts time.Time, session string, price float64, wantSession string, wantPrice float64) {
		t.Helper()
		src.items = map[string]ds.Quote{"AAPL": {Symbol: "AAPL", TS: ts.UnixMilli(), Price: price, Session: session}}
		all, _, err := u.Quotes(t.Context(), []string{"AAPL"})
		q := all["AAPL"]
		if err != nil || q.Session != wantSession || q.Price != wantPrice || u.quotes["AAPL"].q != q {
			t.Errorf("收到 %s %v，期望 %s %v，得到 %+v：%v", session, price, wantSession, wantPrice, q, err)
		}
	}
	check(trade, "regular", 103, "regular", 103)
	now = trade.Add(72*time.Minute + 5*time.Second)
	check(trade.Add(-time.Second), "closed", 102, "closed", 102)
	now = now.Add(2 * time.Minute)
	check(trade, "regular", 103, "closed", 102)
	now = trade.Add(16 * time.Hour)
	check(now, "closed", 102, "closed", 102) // 次日盘前快照不能锁住新场次
	now = trade.Add(18 * time.Hour)
	check(now, "regular", 105, "regular", 105)
}
