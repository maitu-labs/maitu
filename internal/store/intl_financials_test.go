package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func fp(v float64) *float64 { return &v }

// v8-G3（G3b）：季度财务同一报告期单季和全年并存（主键带 period_type），整只替换，空结果不清旧行，NULL 不变成 0；重复 Open 幂等。
func TestIntlFinancialsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	at := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)
	rows := []ds.MarketFinancial{
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodQuarter, Revenue: fp(114477000000), RevenueYoY: fp(7.9), NetIncome: fp(27466000000), EPS: fp(1.85), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodFY, Revenue: fp(478834000000), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-06-27", PeriodType: ds.PeriodQuarter, Revenue: fp(94036000000), Currency: "USD", Source: "eastmoney"},
	}
	if err := s.ReplaceIntlFinancials(ctx, "US", "AAPL", rows, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.IntlFinancials(ctx, "US", "AAPL")
	if err != nil || len(got) != 3 {
		t.Fatalf("got %d rows err=%v", len(got), err)
	}
	if got[0].PeriodType != "Q" || *got[0].Revenue != 114477000000 || got[1].PeriodType != "FY" || *got[1].Revenue != 478834000000 {
		t.Fatalf("单季应排在同期全年前面，且全年不覆盖单季：%+v %+v", got[0].MarketFinancial, got[1].MarketFinancial)
	}
	if got[0].NetIncomeYoY != nil || got[0].ROE != nil || got[1].EPS != nil {
		t.Fatal("缺的字段应为 nil，不是 0")
	}
	if got[0].FetchedAt != "2026-12-21T13:00:00Z" || got[2].PeriodEnd != "2026-06-27" {
		t.Fatalf("fetchedAt/顺序 = %+v", got)
	}
	// 空结果不清掉上一次的行
	if err := s.ReplaceIntlFinancials(ctx, "US", "AAPL", nil, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.IntlFinancials(ctx, "US", "AAPL"); len(got) != 3 {
		t.Fatalf("空结果后剩 %d 行，应保留 3 行", len(got))
	}
	// 非空结果整只替换：插件不再给的旧报告期删掉
	if err := s.ReplaceIntlFinancials(ctx, "US", "AAPL", rows[:1], at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.IntlFinancials(ctx, "US", "AAPL"); len(got) != 1 || got[0].FetchedAt != "2026-12-21T15:00:00Z" {
		t.Fatalf("替换后 = %+v", got)
	}
	// 不合法的口径或日期整批拒绝，旧数据不动
	if err := s.ReplaceIntlFinancials(ctx, "US", "AAPL", []ds.MarketFinancial{{PeriodEnd: "2026-09-26", PeriodType: "H1", Currency: "USD"}}, at); err == nil {
		t.Fatal("periodType H1 应被拒绝")
	}
	if err := s.ReplaceIntlFinancials(ctx, "US", "aapl", rows, at); err == nil {
		t.Fatal("小写代码应被拒绝")
	}
	if got, _ := s.IntlFinancials(ctx, "US", "AAPL"); len(got) != 1 {
		t.Fatalf("拒绝后剩 %d 行", len(got))
	}
	// 别的代码互不影响
	if got, _ := s.IntlFinancials(ctx, "US", "BABA"); len(got) != 0 {
		t.Fatalf("BABA 应为空：%+v", got)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("重复 Open: %v", err)
	}
	defer s2.Close()
	if got, _ := s2.IntlFinancials(ctx, "US", "AAPL"); len(got) != 1 {
		t.Fatalf("重开后剩 %d 行", len(got))
	}
}

// v8-G3：intl_fetch_state 的状态转换与 G3a 约定一致：failed_since 只在由好变坏时写；pending 不抹掉 failed；ok/none 清原因并记 last_ok_at。
func TestIntlFetchStateTransitions(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	get := func() IntlFetchState {
		t.Helper()
		st, ok, err := s.IntlFetchStateOf(ctx, "US", "AAPL", IntlFinancialsDataset)
		if err != nil || !ok {
			t.Fatalf("state ok=%v err=%v", ok, err)
		}
		return st
	}
	if _, ok, err := s.IntlFetchStateOf(ctx, "US", "AAPL", IntlFinancialsDataset); ok || err != nil {
		t.Fatalf("没同步过应 found=false，得到 ok=%v err=%v", ok, err)
	}
	// 第一次就是 pending
	if err := s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchPending, "", "", t0); err != nil {
		t.Fatal(err)
	}
	if st := get(); st.Status != "pending" || st.CheckedAt != "2026-12-21T10:00:00Z" || st.LastOKAt != "" {
		t.Fatalf("pending = %+v", st)
	}
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchOK, "", "", t0.Add(time.Minute))
	if st := get(); st.Status != "ok" || st.LastOKAt != "2026-12-21T10:01:00Z" || st.FailedSince != "" || st.Reason != "" {
		t.Fatalf("ok = %+v", st)
	}
	// ok 之后插件回 -32003：状态记 pending，last_ok_at 不动（与 G3a 一致）
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchPending, "", "", t0.Add(2*time.Minute))
	if st := get(); st.Status != "pending" || st.LastOKAt != "2026-12-21T10:01:00Z" || st.CheckedAt != "2026-12-21T10:02:00Z" {
		t.Fatalf("ok 后 pending = %+v", st)
	}
	// 由好变坏：failed_since 写 at（插件给的失败时间）
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchFailed, "东财 F10 403", "2026-12-21T10:05:00+08:00", t0.Add(10*time.Minute))
	if st := get(); st.Status != "failed" || st.FailedSince != "2026-12-21T02:05:00Z" || st.Reason != "东财 F10 403" || st.LastOKAt != "2026-12-21T10:01:00Z" {
		t.Fatalf("failed = %+v", st)
	}
	// 继续失败：failed_since 不变，原因更新；pending 不抹掉 failed
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchFailed, "超时", "", t0.Add(20*time.Minute))
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchPending, "", "", t0.Add(30*time.Minute))
	if st := get(); st.Status != "failed" || st.FailedSince != "2026-12-21T02:05:00Z" || st.Reason != "超时" || st.CheckedAt != "2026-12-21T10:30:00Z" {
		t.Fatalf("失败后 pending = %+v", st)
	}
	// none：清原因与 failed_since，last_ok_at=now
	_ = s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, IntlFetchNone, "x", "", t0.Add(time.Hour))
	if st := get(); st.Status != "none" || st.FailedSince != "" || st.Reason != "" || st.LastOKAt != "2026-12-21T11:00:00Z" {
		t.Fatalf("none = %+v", st)
	}
	if err := s.SetIntlFetchState(ctx, "US", "AAPL", IntlFinancialsDataset, "weird", "", "", t0); err == nil {
		t.Fatal("未知状态应报错")
	}
	all, err := s.IntlFetchStates(ctx, "US", IntlFinancialsDataset)
	if err != nil || len(all) != 1 || all["AAPL"].Status != "none" {
		t.Fatalf("states = %+v err=%v", all, err)
	}
	if other, _ := s.IntlFetchStates(ctx, "US", "events"); len(other) != 0 {
		t.Fatalf("别的 dataset 应为空：%+v", other)
	}
}
