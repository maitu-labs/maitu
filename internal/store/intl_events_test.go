package store

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func boolp(v bool) *bool { return &v }

// v8-G3：财报日先删后写——今天以后的旧行被替换，今天以前已入库的保留，传进来的过去日期不入库；estimated 三态。
func TestReplaceIntlEarnings(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if _, err := s.ReplaceIntlEarnings(ctx, "US", "AAPL", "2026-10-01", []ds.MarketEvent{
		{Symbol: "AAPL", Type: "earnings", Date: "2026-10-30", Timing: "amc", Estimated: boolp(false), Source: "yahoo"},
		{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28", Timing: "amc", Estimated: boolp(true), Source: "yahoo"},
	}, now); err != nil {
		t.Fatal(err)
	}
	n, err := s.ReplaceIntlEarnings(ctx, "US", "AAPL", "2026-12-21", []ds.MarketEvent{
		{Symbol: "AAPL", Type: "earnings", Date: "2026-12-01"},                        // 过去：不入库
		{Symbol: "AAPL", Type: "earnings", Date: "2027-02-03", DateEnd: "2027-02-07"}, // 改期，estimated 未知
		{Symbol: "AAPL", Type: "earnings", Date: "2027-03-01", Timing: "noon"},        // 时点不合法：跳过
		{Symbol: "MSFT", Type: "earnings", Date: "2027-01-27"},                        // 别的代码：跳过
		{Symbol: "AAPL", Type: "earnings", Date: "2027/04/01"},                        // 日期不合法：跳过
	}, now)
	if err != nil || n != 1 {
		t.Fatalf("写入条数：%d %v", n, err)
	}
	rows, err := s.IntlEarnings(ctx, "US", "AAPL", "2000-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Date != "2026-10-30" || rows[1].Date != "2027-02-03" {
		t.Fatalf("今天以前的保留、以后的替换：%+v", rows)
	}
	if rows[0].Estimated == nil || *rows[0].Estimated || rows[1].Estimated != nil || rows[1].DateEnd != "2027-02-07" {
		t.Fatalf("estimated 三态与区间：%+v", rows)
	}
	future, _ := s.IntlEarnings(ctx, "US", "AAPL", "2026-12-21")
	if len(future) != 1 {
		t.Fatalf("从今天起只有一条：%+v", future)
	}
	between, err := s.IntlEarningsBetween(ctx, "US", []string{"AAPL", "MSFT"}, "2027-01-01", "2027-12-31")
	if err != nil || len(between) != 1 || between[0].Symbol != "AAPL" {
		t.Fatalf("区间读取：%+v %v", between, err)
	}
	// 插件回 none：空列表等于清掉今天以后的
	if _, err := s.ReplaceIntlEarnings(ctx, "US", "AAPL", "2026-12-21", nil, now); err != nil {
		t.Fatal(err)
	}
	if future, _ := s.IntlEarnings(ctx, "US", "AAPL", "2026-12-21"); len(future) != 0 {
		t.Fatalf("none 后今天以后应为空：%+v", future)
	}
	if _, err := s.ReplaceIntlEarnings(ctx, "CN", "600519", "2026-12-21", nil, now); err == nil {
		t.Fatal("A 股代码不能写进美股事件表")
	}
}

// 美股财报不进 A 股的 corporate_event：读它的事件日历、首页、AI 与 MCP 工具看不到美股代码。
func TestIntlEarningsNotInCorporateEvents(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if _, err := s.ReplaceIntlEarnings(ctx, "US", "AAPL", "2026-12-21", []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28"}}, now); err != nil {
		t.Fatal(err)
	}
	all, err := s.CorporateEvents(ctx, nil, "2000-01-01", "2099-12-31")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Code == "AAPL" {
			t.Fatalf("美股财报不应出现在 corporate_event：%+v", e)
		}
	}
}

// 一致预期：缺的存 NULL 读回 nil（不拿 0 充数）；评级五项要么都有要么 nil；两种币种分开。
func TestIntlEstimateRoundTrip(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if _, ok, err := s.IntlEstimate(ctx, "US", "BABA"); ok || err != nil {
		t.Fatalf("没有记录时 found=false：%v %v", ok, err)
	}
	eps, rev, tm := 15.2, 2.5e11, 150.0
	if err := s.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "BABA", Period: "2026-12-31", EpsEstimate: &eps, RevenueEstimate: &rev,
		Currency: "cny", TargetMean: &tm, TargetCurrency: "USD", AsOf: "2026-12-21T09:00:00Z", Source: "yahoo"}, now); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.IntlEstimate(ctx, "US", "BABA")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if e.EPS == nil || *e.EPS != 15.2 || e.Revenue == nil || *e.Revenue != 2.5e11 || e.Currency != "CNY" || e.TargetCurrency != "USD" ||
		e.TargetHigh != nil || e.TargetLow != nil || e.Ratings != nil || e.Period != "2026-12-31" || e.FetchedAt == "" {
		t.Fatalf("读回：%+v", e)
	}
	if err := s.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "BABA", Ratings: &ds.MarketRatings{Buy: 3, Hold: 1}}, now); err != nil {
		t.Fatal(err)
	}
	e, _, _ = s.IntlEstimate(ctx, "US", "BABA")
	if e.EPS != nil || e.Ratings == nil || e.Ratings.Buy != 3 || e.Ratings.StrongBuy != 0 {
		t.Fatalf("整行替换：%+v", e)
	}
	if err := s.DeleteIntlEstimate(ctx, "US", "BABA"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.IntlEstimate(ctx, "US", "BABA"); ok {
		t.Fatal("删除后应没有")
	}
}

// 同步状态：失败起始时间只在由好变坏时写；pending 不覆盖 failed；成功清掉失败。
func TestIntlFetchStateTransitions(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	t0 := time.Date(2026, 12, 21, 13, 5, 0, 0, time.UTC)
	if _, ok, _ := s.IntlFetchStateOf(ctx, "US", "AAPL", IntlDatasetEvents); ok {
		t.Fatal("从没同步过 found=false")
	}
	if err := s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, IntlFetchOK, "", "", t0); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(time.Hour)
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, IntlFetchFailed, "上游不可用", "", t1)
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, IntlFetchFailed, "上游限流", "", t1.Add(time.Hour))
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, IntlFetchPending, "", "", t1.Add(2*time.Hour))
	st, ok, err := s.IntlFetchStateOf(ctx, "US", "AAPL", IntlDatasetEvents)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if st.Status != IntlFetchFailed || st.Reason != "上游限流" || st.FailedSince != ts(t1) || st.LastOKAt != ts(t0) || st.CheckedAt != ts(t1.Add(2*time.Hour)) {
		t.Fatalf("连续失败保持第一次失败时间，pending 不覆盖 failed：%+v", st)
	}
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, IntlFetchNone, "", "", t1.Add(3*time.Hour))
	st, _, _ = s.IntlFetchStateOf(ctx, "US", "AAPL", IntlDatasetEvents)
	if st.Status != IntlFetchNone || st.Reason != "" || st.FailedSince != "" || st.LastOKAt != ts(t1.Add(3*time.Hour)) {
		t.Fatalf("成功后清掉失败：%+v", st)
	}
	_ = s.SetIntlFetchState(ctx, "US", "MSFT", IntlDatasetEstimates, IntlFetchPending, "", "", t0)
	all, err := s.IntlFetchStates(ctx, "US", IntlDatasetEvents)
	if err != nil || len(all) != 1 || all["AAPL"].Status != IntlFetchNone {
		t.Fatalf("按类别读：%+v %v", all, err)
	}
	if err := s.SetIntlFetchState(ctx, "US", "AAPL", IntlDatasetEvents, "weird", "", "", t0); err == nil {
		t.Fatal("未知状态应报错")
	}
}
