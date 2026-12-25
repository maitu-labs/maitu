package job

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quality"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func domainByKey(t *testing.T, domains []HealthDomain, key string) HealthDomain {
	t.Helper()
	for _, d := range domains {
		if d.Domain == key {
			return d
		}
	}
	t.Fatalf("domain %s not found in %+v", key, domains)
	return HealthDomain{}
}

func TestCoreHealthDomainsMapInputStatuses(t *testing.T) {
	inputs := []CoreInput{
		{Role: market.RoleClose, Metric: ds.CNHS300Close, Label: "沪深300 收盘价", Status: InputOK, Count: 5000, Latest: "2026-12-09", Expected: "2026-12-09"},
		{Role: market.RolePE, Metric: ds.CNHS300PE, Label: "沪深300 市盈率", Status: InputStale, Count: 5000, Latest: "2026-12-01", Expected: "2026-12-09", Lag: 6},
		{Role: market.RoleBondY10, Metric: ds.CNBondY10, Label: "10 年期国债收益率", Status: InputShort, Count: 25, Note: "只有 25 个交易日"},
		{Role: market.RoleAmount, Metric: ds.CNCSIAllAmount, Label: "全市场成交额", Status: InputMissing, Note: "本地还没有这项数据"},
		{Role: market.RoleBreadth, Metric: ds.CNBreadthMA200, Label: "市场广度", Status: InputDisabled, Note: "未配置个股数据源"},
	}
	domains := CoreHealthDomains(inputs)
	if d := domainByKey(t, domains, "core.hs300_close"); d.Status != HealthOK || d.Fix != nil || d.Coverage == nil || *d.Coverage != 1 {
		t.Fatalf("ok close: %+v", d)
	}
	pe := domainByKey(t, domains, "core.hs300_pe")
	if pe.Status != HealthStale || pe.Fix == nil || pe.Fix.Action != "sync.core" || !strings.Contains(pe.Detail, "落后 6 个交易日") {
		t.Fatalf("stale pe: %+v", pe)
	}
	if !strings.Contains(strings.Join(pe.Affects, "、"), "仓位建议") {
		t.Fatalf("pe should affect position advice: %+v", pe.Affects)
	}
	bond := domainByKey(t, domains, "core.bond_y10")
	if bond.Status != HealthPartial || bond.Coverage == nil || *bond.Coverage >= 0.2 || bond.Fix.Label != "补齐历史" {
		t.Fatalf("short bond: %+v", bond)
	}
	if d := domainByKey(t, domains, "core.amount"); d.Status != HealthMissing || d.Fix == nil {
		t.Fatalf("missing amount: %+v", d)
	}
	if d := domainByKey(t, domains, "core.breadth"); d.Status != HealthDisabled || d.Fix != nil || d.Group != HealthGroupStocks {
		t.Fatalf("disabled breadth: %+v", d)
	}
}

func TestSuspectRules(t *testing.T) {
	cases := []struct {
		name string
		got  bool
		want bool
	}{
		{"成交额 5.1 倍", AmountJumpSuspect(1e12, 5.1e12), true},
		{"成交额 4.9 倍", AmountJumpSuspect(1e12, 4.9e12), false},
		{"成交额跌到 1/6", AmountJumpSuspect(6e12, 1e12), true},
		{"成交额缺前值", AmountJumpSuspect(0, 1e12), false},
		{"PE 跳 31%", PEJumpSuspect(12, 15.72), true},
		{"PE 跌 31%", PEJumpSuspect(12, 8.28), true},
		{"PE 跳 29%", PEJumpSuspect(12, 15.48), false},
		{"覆盖率降 6%", CoverageDropSuspect(5000, 4700), true},
		{"覆盖率降 4%", CoverageDropSuspect(5000, 4800), false},
		{"前一日没有数据", CoverageDropSuspect(0, 10), false},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %v want %v", c.name, c.got, c.want)
		}
	}
	if reason := SeriesJumpCheck(ds.CNCSIAllAmount, []ds.Point{{Date: "2026-12-08", Value: 1e12}, {Date: "2026-12-09", Value: 6e12}}); !strings.Contains(reason, "6.0 倍") {
		t.Fatalf("amount jump reason: %q", reason)
	}
	if reason := SeriesJumpCheck(ds.CNHS300PE, []ds.Point{{Date: "2026-12-08", Value: 12}, {Date: "2026-12-09", Value: 12.5}}); reason != "" {
		t.Fatalf("normal pe should not be suspect: %q", reason)
	}
	if reason := SeriesJumpCheck(ds.CNBondY10, []ds.Point{{Value: 1}, {Value: 9}}); reason != "" {
		t.Fatalf("rules only apply to amount and pe: %q", reason)
	}
}

func TestMarkSuspectNeverMasksWorseStatus(t *testing.T) {
	d := HealthDomain{Status: HealthStale, Detail: "落后 3 个交易日"}
	MarkSuspect(&d, "成交额跳变")
	if d.Status != HealthStale || !strings.Contains(d.Detail, "成交额跳变") {
		t.Fatalf("stale must stay stale: %+v", d)
	}
	ok := HealthDomain{Status: HealthOK}
	MarkSuspect(&ok, "成交额跳变")
	if ok.Status != HealthSuspect || ok.Detail != "成交额跳变" {
		t.Fatalf("ok becomes suspect: %+v", ok)
	}
}

// 方案 0.3：健康诊断曾把“个股日线”标为“最新”，实际只有 6 只股票有数据。
func TestStockHealthJudgesCoverageNotLatestDate(t *testing.T) {
	six := StockHealthDomain(StockHealthInput{Expected: "2026-12-09", Latest: "2026-12-09", Listed: 6, Covered: 6, Current: 6, HasSource: true})
	if six.Status == HealthOK || six.Coverage == nil || *six.Coverage > 0.01 {
		t.Fatalf("6 stocks with today's bars must not be ok: %+v", six)
	}
	if six.Fix == nil || six.Fix.Action != "sync.stocks" {
		t.Fatalf("partial market should offer backfill: %+v", six)
	}
	half := StockHealthDomain(StockHealthInput{Expected: "2026-12-09", Latest: "2026-12-09", Listed: 5400, Covered: 5400, Current: 2700, HasSource: true})
	if half.Status != HealthPartial || !strings.Contains(half.Detail, "2700 / 5400") {
		t.Fatalf("half coverage: %+v", half)
	}
	full := StockHealthDomain(StockHealthInput{Expected: "2026-12-09", Latest: "2026-12-09", Listed: 5400, Covered: 5400, Current: 5300, HasSource: true,
		PrevCount: 5350, LastCount: 5300})
	if full.Status != HealthOK || full.Fix != nil {
		t.Fatalf("98%% coverage should be ok: %+v", full)
	}
	stale := StockHealthDomain(StockHealthInput{Expected: "2026-12-09", Latest: "2026-12-01", Listed: 5400, Covered: 5400, Current: 0, HasSource: true})
	if stale.Status != HealthStale {
		t.Fatalf("all behind should be stale: %+v", stale)
	}
	if d := StockHealthDomain(StockHealthInput{Expected: "2026-12-09"}); d.Status != HealthDisabled {
		t.Fatalf("no source and no data: %+v", d)
	}
	if d := StockHealthDomain(StockHealthInput{Expected: "2026-12-09", HasSource: true, Listed: 5400}); d.Status != HealthMissing {
		t.Fatalf("no bars: %+v", d)
	}
}

func TestStockHealthSuspectRules(t *testing.T) {
	base := StockHealthInput{Expected: "2026-12-09", Latest: "2026-12-09", Listed: 5400, Covered: 5400, Current: 5300, HasSource: true}
	drop := base
	drop.PrevCount, drop.LastCount = 5600, 5200
	if d := StockHealthDomain(drop); d.Status != HealthSuspect || !strings.Contains(d.Detail, "少") || d.Fix == nil {
		t.Fatalf("coverage drop should be suspect: %+v", d)
	}
	// 覆盖率不足时先报 partial，不被“可疑”掩盖
	partial := drop
	partial.Current = 3000
	if d := StockHealthDomain(partial); d.Status != HealthPartial {
		t.Fatalf("partial must win over suspect: %+v", d)
	}
	cc := base
	cc.CrossCheck = CrossCheckIssue{Count: 2, Summary: "多源交叉核对发现不一致", GapSource: "tencent", GapCodes: []string{"600000"}, Recheck: []string{"600000"}}
	d := StockHealthDomain(cc)
	if d.Status != HealthSuspect || d.Fix == nil || d.Fix.Action != "gapfill" {
		t.Fatalf("crosscheck inconsistency should offer gapfill: %+v", d)
	}
	cc.CrossCheck.GapCodes = nil
	if d := StockHealthDomain(cc); d.Fix == nil || d.Fix.Action != "crosscheck" {
		t.Fatalf("close diffs only should offer recheck: %+v", d)
	}
}

func TestCrossCheckIssuesIgnoresRecentDiffs(t *testing.T) {
	if got := CrossCheckIssues(nil); got.Count != 0 {
		t.Fatalf("nil result: %+v", got)
	}
	res := &CrossCheckResult{At: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC), Sources: []CrossSource{
		{Source: "tencent", Close: 1, OnlySource: 2, Recent: 5},
		{Source: "tdx", Recent: 3},
	}, Diffs: []quality.Diff{
		{Code: "600000", Src: "tencent", Kind: "only_source"},
		{Code: "600000", Src: "tencent", Kind: "only_source"},
		{Code: "000001", Src: "tencent", Kind: "close"},
		{Code: "300750", Src: "tencent", Kind: "only_source", Recent: true},
		{Code: "688981", Src: "tdx", Kind: "close", Recent: true},
	}}
	got := CrossCheckIssues(res)
	if got.Count != 3 || got.GapSource != "tencent" || strings.Join(got.GapCodes, ",") != "600000" || strings.Join(got.Recheck, ",") != "600000,000001" {
		t.Fatalf("crosscheck issues: %+v", got)
	}
	if !strings.Contains(got.Summary, "收盘价不一致 1 处") || strings.Contains(got.Summary, "tdx") {
		t.Fatalf("summary should only list non-recent diffs: %s", got.Summary)
	}
	if clean := CrossCheckIssues(&CrossCheckResult{Sources: []CrossSource{{Source: "tdx", Recent: 9}}}); clean.Count != 0 {
		t.Fatalf("recent-only diffs are not suspect: %+v", clean)
	}
}

func TestNameHealthDomainCoverage(t *testing.T) {
	if d := NameHealthDomain(5400, 0, ""); d.Status != HealthMissing || d.Fix == nil || d.Fix.Action != "sync.names" {
		t.Fatalf("no names: %+v", d)
	}
	if d := NameHealthDomain(5400, 5000, ""); d.Status != HealthPartial {
		t.Fatalf("93%% names: %+v", d)
	}
	if d := NameHealthDomain(5400, 5390, "2026-12-09 08:30"); d.Status != HealthOK || d.Latest != "2026-12-09 08:30" {
		t.Fatalf("99.8%% names: %+v", d)
	}
	// 清单里只有自选几只、名称也只有几条：按全市场下限算，不能显示正常
	if d := NameHealthDomain(6, 6, ""); d.Status != HealthPartial {
		t.Fatalf("tiny list: %+v", d)
	}
}

func TestDailyRefreshAndQuoteDomains(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, ds.Shanghai)
	base := HealthDomain{Domain: HealthDomainBoards}
	if d := DailyRefreshDomain(base, 0, time.Time{}, now, 48*time.Hour); d.Status != HealthMissing {
		t.Fatalf("no boards: %+v", d)
	}
	if d := DailyRefreshDomain(base, 900, now.Add(-72*time.Hour), now, 48*time.Hour); d.Status != HealthStale || !strings.Contains(d.Detail, "48") {
		t.Fatalf("old boards: %+v", d)
	}
	if d := DailyRefreshDomain(base, 900, now.Add(-2*time.Hour), now, 48*time.Hour); d.Status != HealthOK {
		t.Fatalf("fresh boards: %+v", d)
	}
	if d := QuoteHealthDomain(QuoteStats{}, "腾讯批量报价"); d.Status != HealthIdle || HealthSeverity(d.Status) != 0 {
		t.Fatalf("no samples is not a problem: %+v", d)
	}
	if d := QuoteHealthDomain(QuoteStats{Samples: 100, Successes: 99, LastMs: 240}, "腾讯批量报价"); d.Status != HealthOK {
		t.Fatalf("99%% success: %+v", d)
	}
	d := QuoteHealthDomain(QuoteStats{Samples: 100, Successes: 80, LastErr: "Get \"https://qt.gtimg.cn/?q=sh600000\": context deadline exceeded", LastErrAt: now}, "腾讯批量报价")
	if d.Status != HealthPartial || d.LastError == nil || !strings.Contains(d.LastError.Plain, "超时") || strings.Contains(d.LastError.Raw, "q=sh600000") {
		t.Fatalf("80%% success: %+v %+v", d, d.LastError)
	}
	if d := QuoteHealthDomain(QuoteStats{Samples: 5}, "腾讯批量报价"); d.Status != HealthMissing {
		t.Fatalf("all failed: %+v", d)
	}
}

func TestQuoteStatsRingKeepsTenMinutes(t *testing.T) {
	var ring quoteStatsRing
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ring.record(t0, 200*time.Millisecond, errors.New("http 502"))
	ring.record(t0.Add(time.Minute), 150*time.Millisecond, nil)
	if s := ring.snapshot(t0.Add(2 * time.Minute)); s.Samples != 2 || s.Successes != 1 || s.LastMs != 150 || s.LastErr != "http 502" {
		t.Fatalf("snapshot: %+v", s)
	}
	if s := ring.snapshot(t0.Add(10*time.Minute + 30*time.Second)); s.Samples != 1 || s.Successes != 1 || s.LastErr != "" {
		t.Fatalf("old samples and errors should age out: %+v", s)
	}
}

func TestHealthRollup(t *testing.T) {
	status, problems := HealthRollup([]HealthDomain{{Status: HealthOK}, {Status: HealthIdle}, {Status: HealthDisabled}})
	if status != HealthOK || problems != 0 {
		t.Fatalf("all ok: %s %d", status, problems)
	}
	status, problems = HealthRollup([]HealthDomain{{Status: HealthSuspect}, {Status: HealthStale}, {Status: HealthPartial}, {Status: HealthMissing, Syncing: true}})
	if status != HealthStale || problems != 3 {
		t.Fatalf("worst non-syncing problem: %s %d", status, problems)
	}
}

func TestHealthExpectedDateWaitsForEveningSync(t *testing.T) {
	cases := map[time.Time]string{
		time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai): "2026-12-09", // 收盘后、例行同步前：今天还不算应有
		time.Date(2026, 12, 10, 19, 0, 0, 0, ds.Shanghai): "2026-12-10",
		time.Date(2026, 12, 12, 10, 0, 0, 0, ds.Shanghai): "2026-12-11", // 周六
		time.Date(2026, 10, 8, 10, 0, 0, 0, ds.Shanghai):  "2026-09-30", // 国庆长假后第一天开盘前
	}
	for now, want := range cases {
		if got := HealthExpectedDate(now); got != want {
			t.Errorf("%s: got %s want %s", now, got, want)
		}
	}
	if got := PrevTradingDate("2026-12-14"); got != "2026-12-11" {
		t.Fatalf("prev trading date over weekend: %s", got)
	}
}

func TestPlainErrorAndSanitize(t *testing.T) {
	cases := map[string]string{
		`Get "https://www.csindex.com.cn/x": context deadline exceeded`: "长时间无响应（超时）",
		"http 403 Forbidden":                        "拒绝访问或限流，稍后会自动重试",
		"eastmoney: http 502":                       "服务暂时不可用",
		"dial tcp 1.2.3.4:7709: connection refused": "网络连接失败",
		"东财冷却中":                                     "此前连续失败，正在冷却，稍后会自动重试",
		"strange failure":                           "同步失败",
	}
	for raw, want := range cases {
		if got := PlainError(raw); got != want {
			t.Errorf("%q: got %q want %q", raw, got, want)
		}
	}
	raw := `Get "https://user:pass@api.example.com/v1/data?token=SECRET&x=1": timeout`
	got := SanitizeError(raw)
	if strings.Contains(got, "SECRET") || strings.Contains(got, "pass") || !strings.Contains(got, "api.example.com/v1/data") {
		t.Fatalf("sanitize: %s", got)
	}
	long := SanitizeError(strings.Repeat("错", 400))
	if len([]rune(long)) != 301 {
		t.Fatalf("truncate to 300 runes + ellipsis: %d", len([]rune(long)))
	}
	e := NewHealthError("中证官网", "context deadline exceeded", time.Time{})
	if e.Plain != "中证官网：长时间无响应（超时）" || e.Raw != "context deadline exceeded" {
		t.Fatalf("health error: %+v", e)
	}
}

func TestNoteDomainResultRecordsAndClears(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "health.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r := NewRunner(st, nil, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }
	r.noteDomainResult(ctx, "core.hs300_pe", errors.New(`Get "https://www.csindex.com.cn/csindex-home/perf/index-perf?indexCode=000300": context deadline exceeded`))
	got := DomainError(ctx, st, "core.hs300_pe", "中证官网")
	if got == nil || got.Plain != "中证官网：长时间无响应（超时）" || strings.Contains(got.Raw, "indexCode") || got.At != "2026-12-10T08:00:00Z" {
		t.Fatalf("recorded error: %+v", got)
	}
	// 用户取消不覆盖上一次的真实失败
	r.noteDomainResult(ctx, "core.hs300_pe", context.Canceled)
	if DomainError(ctx, st, "core.hs300_pe", "") == nil {
		t.Fatal("cancel should not clear the last failure")
	}
	r.noteDomainResult(ctx, "core.hs300_pe", nil)
	if got := DomainError(ctx, st, "core.hs300_pe", ""); got != nil {
		t.Fatalf("success should clear: %+v", got)
	}
	if CoreHealthDomainKey(ds.CNHS300PE) != "core.hs300_pe" || CoreHealthDomainKey(ds.CNHS300TRClose) != "core.hs300_tr" || CoreHealthDomainKey("x") != "" {
		t.Fatal("core domain keys")
	}
}

// v7 H2：两融、流通市值（T+1 发布）按“应到日期”报：应到前一交易日；缺几天、什么时候自动补、按钮“立即补数”。
func TestCoreHealthLaggedInputsReportDueDate(t *testing.T) {
	out := CoreHealthDomains([]CoreInput{
		{Role: market.RoleMarginBuy, Metric: ds.CNMarginBuy, Label: "两融融资买入额", Status: InputStale, Count: 4000, Latest: "2026-12-17", Expected: "2026-12-21", Lag: 2},
		{Role: market.RoleFloatMV, Metric: ds.CNMarketFloatMV, Label: "A股总流通市值", Status: InputOK, Count: 4000, Latest: "2026-12-18", Expected: "2026-12-21", Lag: 1},
		{Role: market.RoleBondY10, Metric: ds.CNBondY10, Label: "10 年国债", Status: InputStale, Count: 4000, Latest: "2026-12-10", Expected: "2026-12-21", Lag: 7},
	})
	margin, floatMV, bond := out[0], out[1], out[2]
	if margin.Status != HealthStale || margin.Expected != "2026-12-18" || !strings.Contains(margin.Detail, "缺 1 个交易日：最新 2026-12-17，应到 2026-12-18") {
		t.Fatalf("两融：%+v", margin)
	}
	if margin.Fix == nil || margin.Fix.Label != "立即补数" || margin.Fix.Action != "sync.core" || !strings.Contains(margin.Recover, "17:30") {
		t.Fatalf("两融的出口：%+v %q", margin.Fix, margin.Recover)
	}
	if floatMV.Status != HealthOK || floatMV.Expected != "2026-12-18" {
		t.Fatalf("流通市值到了前一交易日就算齐：%+v", floatMV)
	}
	if bond.Expected != "2026-12-21" || bond.Fix.Label == "立即补数" || bond.Recover != "" {
		t.Fatalf("当天就该有的输入不按滞后口径：%+v", bond)
	}
}

// 首次初始化第一遍之后：当天的日线是齐的（按“到没到最新”看是 100%），但多数股票只有最近一年多。
// 数据健康不能把它显示成“正常”。
func TestStockHealthDomainFlagsShallowHistory(t *testing.T) {
	in := StockHealthInput{Expected: "2026-12-10", Latest: "2026-12-10", Listed: 5200, Covered: 5200, Current: 5200, HasSource: true}
	if d := StockHealthDomain(in); d.Status != HealthOK {
		t.Fatalf("历史完整时：%+v", d)
	}
	in.HistoryPending, in.Shallow = true, 5200
	d := StockHealthDomain(in)
	if d.Status != HealthPartial || !strings.Contains(d.Detail, "5200 只只有最近一年多的日线") || d.Fix == nil || d.Fix.Action != "sync.stocks" {
		t.Fatalf("长历史没就绪时应是部分完成并写明原因：%+v", d)
	}
	in.Shallow, in.ValuationRedo = 0, 3100 // 日线补完了、估值还在重算：仍然没就绪
	if d := StockHealthDomain(in); d.Status != HealthPartial || !strings.Contains(d.Detail, "3100 只的估值待按完整历史重算") {
		t.Fatalf("估值重算中：%+v", d)
	}
}
