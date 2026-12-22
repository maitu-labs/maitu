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
