package job

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// v8-G2：美股估值（报价头缓存与每日快照，方案 4.5、C2）。

func fptr(v float64) *float64 { return &v }

func (f *fakeUSSource) Fundamentals(_ context.Context, _ string, symbols []string) ([]ds.MarketFundamental, error) {
	f.mu.Lock()
	f.fundReqs = append(f.fundReqs, slices.Clone(symbols))
	err := f.fundErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := make([]ds.MarketFundamental, 0, len(symbols))
	for _, s := range symbols {
		switch s {
		case "SPX":
			out = append(out, ds.MarketFundamental{Symbol: s}) // 指数：什么都没有
		case "LOSS":
			out = append(out, ds.MarketFundamental{Symbol: s, MarketCap: fptr(5e8), PeTTM: fptr(-8), DividendYield: fptr(0), AsOf: "2026-12-17"})
		default:
			out = append(out, ds.MarketFundamental{Symbol: s, MarketCap: fptr(1e12), PeTTM: fptr(30), PB: fptr(10), DividendYield: fptr(0.5), AsOf: "2026-12-17"})
		}
	}
	return out, nil
}

func (f *fakeUSSource) fundCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fundReqs)
}

func TestUSValuationFromCleansZeroAndLoss(t *testing.T) {
	now := time.Now()
	v := usValuationFrom(ds.MarketFundamental{Symbol: "QQQ", MarketCap: fptr(3e11), PeTTM: fptr(0), PB: fptr(-1), DividendYield: fptr(0)}, now)
	if v.MarketCap == nil || v.PeTTM != nil || v.PB != nil || v.DividendYieldPct != nil || v.Loss || v.Empty() {
		t.Fatalf("0 与负数当作没有：%+v", v)
	}
	v = usValuationFrom(ds.MarketFundamental{Symbol: "LOSS", PeTTM: fptr(-3)}, now)
	if v.PeTTM != nil || !v.Loss || v.Empty() {
		t.Fatalf("负 PE 标亏损：%+v", v)
	}
	v = usValuationFrom(ds.MarketFundamental{Symbol: "AAPL", DividendYield: fptr(0.33), AsOf: "12/17"}, now)
	if v.DividendYieldPct == nil || *v.DividendYieldPct != 0.33 || v.AsOf != "" {
		t.Fatalf("股息率不再乘 100；日期格式不对时丢掉：%+v", v)
	}
	if !usValuationFrom(ds.MarketFundamental{Symbol: "SPX"}, now).Empty() {
		t.Fatal("四项都没有应为 Empty")
	}
}

func TestUSMarketValuationCacheAndStale(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, _ := newUSTest(t, now)
	ctx := t.Context()
	v, ok, err := u.Valuation(ctx, "AAPL")
	if err != nil || !ok || v.PeTTM == nil || *v.PeTTM != 30 || v.Source != USValuationSource {
		t.Fatalf("第一次：%+v %v %v", v, ok, err)
	}
	u.Valuation(ctx, "AAPL")
	if src.fundCalls() != 1 {
		t.Fatalf("10 分钟内应命中缓存：%d", src.fundCalls())
	}
	// 过了 10 分钟、插件出错：返回上次的值并标 stale
	u.now = func() time.Time { return now.Add(11 * time.Minute) }
	src.mu.Lock()
	src.fundErr = errors.New("上游超时")
	src.mu.Unlock()
	v, ok, err = u.Valuation(ctx, "AAPL")
	if err != nil || !ok || !v.Stale || v.PeTTM == nil {
		t.Fatalf("出错时应返回上次的值：%+v %v %v", v, ok, err)
	}
	// 上次的值超过 24 小时：不再返回（整条不出现）
	u.now = func() time.Time { return now.Add(25 * time.Hour) }
	if _, ok, err = u.Valuation(ctx, "AAPL"); err == nil || ok {
		t.Fatalf("上次的值太旧不应返回：%v %v", ok, err)
	}
	u.now = func() time.Time { return now.Add(11 * time.Minute) }
	// 没有上次的值：返回错误
	if _, ok, err = u.Valuation(ctx, "MSFT"); err == nil || ok {
		t.Fatalf("没有上次的值应报错：%v %v", ok, err)
	}
	// 插件不提供估值：不返回旧缓存
	src.mu.Lock()
	src.fundErr = ds.ErrNotSupported
	src.mu.Unlock()
	if _, ok, err = u.Valuation(ctx, "AAPL"); !errors.Is(err, ds.ErrNotSupported) || ok {
		t.Fatalf("不提供估值：%v %v", ok, err)
	}
	// 卸载插件：报价头这一条要消失，不返回缓存
	u.source = func() (ds.MarketSource, string, bool) { return nil, "", false }
	if _, ok, err = u.Valuation(ctx, "AAPL"); !errors.Is(err, ErrUSNotInstalled) || ok {
		t.Fatalf("卸载后：%v %v", ok, err)
	}
}

func TestUSValuationSnapshotDaily(t *testing.T) {
	// 北京 2026-12-18 08:00 = 美东 12-17 19:00：定稿 12-17，不在交易时段
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	for _, c := range []string{"AAPL", "LOSS", "SPX"} {
		if err := st.WatchStock(ctx, store.SecUS, c, now); err != nil {
			t.Fatal(err)
		}
	}
	did := u.RunOnce(ctx)
	if !slices.Contains(did, "bars") || slices.Contains(did, "valuation") {
		t.Fatalf("估值快照不进同步结果：%v", did)
	}
	// 只对自选美股（不含隔夜小卡的指数、中概股、ETF），按 maxBatch=2 分批
	var asked []string
	for _, r := range src.fundReqs {
		if len(r) > 2 {
			t.Fatalf("每批不超过 maxBatch：%v", r)
		}
		asked = append(asked, r...)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"AAPL", "LOSS", "SPX"}) {
		t.Fatalf("只问自选美股：%v", asked)
	}
	rows, err := st.IntlValuations(ctx, "US", "AAPL", "", "")
	if err != nil || len(rows) != 1 || rows[0].Date != "2026-12-17" || *rows[0].DividendYield != 0.5 || *rows[0].PeTTM != 30 {
		t.Fatalf("AAPL 快照：%+v %v", rows, err)
	}
	rows, _ = st.IntlValuations(ctx, "US", "LOSS", "", "")
	if len(rows) != 1 || rows[0].PeTTM == nil || *rows[0].PeTTM != -8 || rows[0].DividendYield != nil {
		t.Fatalf("亏损股照存负 PE、股息率 0 存 NULL：%+v", rows)
	}
	if rows, _ = st.IntlValuations(ctx, "US", "SPX", "", ""); len(rows) != 0 {
		t.Fatalf("四项全缺不写：%+v", rows)
	}
	if done, _ := st.Setting(ctx, settingUSValuationDone); done != "2026-12-17" {
		t.Fatalf("应记完成：%q", done)
	}
	// 同一定稿日不再取
	n := src.fundCalls()
	u.RunOnce(ctx)
	if src.fundCalls() != n {
		t.Fatalf("同一天不应再取：%d → %d", n, src.fundCalls())
	}
}

func TestUSValuationSnapshotFailureDoesNotBlockBars(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	if err := st.WatchStock(ctx, store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	src.fundErr = errors.New("上游超时")
	did := u.RunOnce(ctx)
	if !slices.Contains(did, "bars") {
		t.Fatalf("估值失败不影响日线完成：%v", did)
	}
	if st := u.Status(ctx); st.SyncError != "" {
		t.Fatalf("估值失败不进同步错误：%q", st.SyncError)
	}
	if done, _ := st.Setting(ctx, settingUSValuationDone); done != "" {
		t.Fatalf("失败不该记完成：%q", done)
	}
	// 30 分钟内不重试；之后重试，第 3 轮仍失败就当天放弃
	n := src.fundCalls()
	u.RunOnce(ctx)
	if src.fundCalls() != n {
		t.Fatal("退避期内不应重试")
	}
	for round := 2; round <= usValuationMaxRounds; round++ {
		now = now.Add(31 * time.Minute)
		u.now = func() time.Time { return now }
		u.RunOnce(ctx)
	}
	if done, _ := st.Setting(ctx, settingUSValuationDone); done != "2026-12-17" {
		t.Fatalf("连续 %d 轮失败应当天放弃：%q", usValuationMaxRounds, done)
	}
	// 插件不提供估值能力：直接记完成，不报错
	u2, src2, st2 := newUSTest(t, time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai))
	_ = st2.WatchStock(ctx, store.SecUS, "AAPL", now)
	src2.fundErr = ds.ErrNotSupported
	u2.RunOnce(ctx)
	if done, _ := st2.Setting(ctx, settingUSValuationDone); done != "2026-12-17" {
		t.Fatalf("不提供估值时应直接记完成：%q", done)
	}
}

func TestUSValuationSnapshotSkipsRegularSession(t *testing.T) {
	// 北京 2026-12-18 00:00 = 美东 12-17 11:00，常规时段内
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, ds.Shanghai)
	u, src, st := newUSTest(t, now)
	ctx := t.Context()
	_ = st.WatchStock(ctx, store.SecUS, "AAPL", now)
	_ = st.SetSetting(ctx, settingUSBarsDone, "2026-12-16")
	if u.syncValuations(ctx, src, "fake-us", "2026-12-16", true) {
		t.Fatal("常规时段内不做估值快照")
	}
	if src.fundCalls() != 0 {
		t.Fatal("常规时段内不应问插件")
	}
}
