package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

func earnBool(v bool) *bool { return &v }

// 北京 2027-01-23 10:00 = 美东 01-22 21:00（冬令时）。
var earnNow = time.Date(2027, 1, 23, 10, 0, 0, 0, ds.Shanghai)

func earnRow(date, timing string, est *bool) store.IntlEvent {
	return store.IntlEvent{Market: "US", Symbol: "AAPL", Type: "earnings", Date: date, Timing: timing, Estimated: est, Source: "yahoo", FetchedAt: "2027-01-20T10:00:00Z"}
}

// v8-G3：报价头标签 14 天以内出现；风险地图提示 7 天以内；预估 / 日期待确认；当天写“今天盘后财报”。
func TestBuildUSEarningsViewBadgeAndRisk(t *testing.T) {
	ok := store.IntlFetchState{Status: store.IntlFetchOK}
	v := buildUSEarningsView(usEarningsView{Code: "AAPL"}, ok, []store.IntlEvent{earnRow("2027-01-28", "amc", earnBool(true))}, earnNow)
	if v.Badge != "6 天后财报 · 预估" || v.Next == nil || v.Next.DaysUntil != 6 {
		t.Fatalf("badge: %+v", v)
	}
	for _, want := range []string{"美东 01-28 盘后", "北京 01-29 清晨", "预估", "Yahoo", "01-20 取"} {
		if !strings.Contains(v.Tip, want) {
			t.Fatalf("悬停应含 %q：%s", want, v.Tip)
		}
	}
	if v.Tip != "美东 01-28 盘后（北京 01-29 清晨） · 预估 · Yahoo，01-20 取" { // “预估”只写一次（v8 G7 P2-3）
		t.Fatalf("悬停整句：%s", v.Tip)
	}
	if v.RiskNote != "财报在 6 天后（美东 01-28 盘后，预估）。财报日可能跳空越过止损价，止损不保证按止损价成交。" {
		t.Fatalf("risk: %q", v.RiskNote)
	}
	v = buildUSEarningsView(usEarningsView{}, ok, []store.IntlEvent{earnRow("2027-02-01", "bmo", nil)}, earnNow)
	if v.Badge != "10 天后财报 · 日期待确认" || v.RiskNote != "" || v.Tip != "美东 02-01 盘前（北京 02-01 晚上） · 日期待确认 · Yahoo，01-20 取" {
		t.Fatalf("10 天：有标签、没有风险提示、日期待确认：%+v", v)
	}
	v = buildUSEarningsView(usEarningsView{}, ok, []store.IntlEvent{earnRow("2027-02-10", "", earnBool(false))}, earnNow)
	if v.Badge != "" || v.RiskNote != "" || v.Next == nil {
		t.Fatalf("19 天：不出标签：%+v", v)
	}
	// 当天盘后：美东 15:00（北京 01-23 04:00）还没发布 → “今天盘后财报”；美东 17:00 以后算已发布，标签消失，换下一次
	before := time.Date(2027, 1, 23, 4, 0, 0, 0, ds.Shanghai)
	today := []store.IntlEvent{earnRow("2027-01-22", "amc", earnBool(false)), earnRow("2027-04-29", "amc", earnBool(true))}
	v = buildUSEarningsView(usEarningsView{}, ok, today, before)
	if v.Badge != "今天盘后财报" || !strings.HasPrefix(v.RiskNote, "财报在今天（美东 01-22 盘后）") {
		t.Fatalf("当天：%+v", v)
	}
	v = buildUSEarningsView(usEarningsView{}, ok, today, earnNow) // 美东 01-22 21:00
	if v.Badge != "" || v.RiskNote != "" || v.Next == nil || v.Next.Date != "2027-04-29" {
		t.Fatalf("当天盘后已发布：标签与风险提示消失，下一次是 04-29：%+v", v)
	}
	bmo := []store.IntlEvent{earnRow("2027-01-22", "bmo", earnBool(false))}
	if v := buildUSEarningsView(usEarningsView{}, ok, bmo, time.Date(2027, 1, 22, 21, 0, 0, 0, ds.Shanghai)); v.Badge != "今天盘前财报" { // 美东 08:00
		t.Fatalf("当天盘前、开盘前：%+v", v)
	}
	if v := buildUSEarningsView(usEarningsView{}, ok, bmo, time.Date(2027, 1, 22, 23, 0, 0, 0, ds.Shanghai)); v.Badge != "" { // 美东 10:00
		t.Fatalf("当天盘前、开盘后已发布：%+v", v)
	}
	if v := buildUSEarningsView(usEarningsView{}, ok, []store.IntlEvent{earnRow("2027-01-22", "", earnBool(false))}, earnNow); v.Badge != "今天财报" {
		t.Fatalf("时点不知道的照常显示到日期过去：%+v", v)
	}
	if v := buildUSEarningsView(usEarningsView{}, ok, nil, earnNow); v.Badge != "" || v.Next != nil || v.Failed {
		t.Fatalf("近期没有财报：什么都不出：%+v", v)
	}
	if v := buildUSEarningsView(usEarningsView{}, store.IntlFetchState{Status: store.IntlFetchNone}, []store.IntlEvent{earnRow("2027-01-28", "", nil)}, earnNow); v.Badge != "" || v.Next != nil {
		t.Fatalf("none（ETF）整块不出现：%+v", v)
	}
}

// v8-G3（Fable 评审）：预估区间已开始、还没结束（美东 01-20 至 01-24，今天 01-22）——标签写“财报在预估区间内 · 预估”，
// 照出风险提示，不能和“近期没有财报”一样什么都没有。
func TestBuildUSEarningsViewInEstimatedWindow(t *testing.T) {
	ok := store.IntlFetchState{Status: store.IntlFetchOK}
	row := earnRow("2027-01-20", "", earnBool(true))
	row.DateEnd = "2027-01-24"
	v := buildUSEarningsView(usEarningsView{}, ok, []store.IntlEvent{row}, earnNow)
	if v.Next == nil || !v.Next.InWindow || v.Next.DaysUntil != 0 || v.Badge != "财报在预估区间内 · 预估" {
		t.Fatalf("区间内：%+v", v)
	}
	if !strings.HasPrefix(v.RiskNote, "财报在预估区间内（美东 01-20 至 01-24，预估）") || !strings.Contains(v.RiskNote, "止损不保证按止损价成交") {
		t.Fatalf("区间内照出风险提示：%q", v.RiskNote)
	}
	if v.Tip != "美东 01-20 至 01-24 · 预估 · Yahoo，01-20 取" {
		t.Fatalf("悬停写区间，不写北京哪天：%q", v.Tip)
	}
	// 还没开始的区间照旧按起始日算“N 天后”
	future := earnRow("2027-01-26", "", earnBool(true))
	future.DateEnd = "2027-01-30"
	if v := buildUSEarningsView(usEarningsView{}, ok, []store.IntlEvent{future}, earnNow); v.Badge != "4 天后财报 · 预估" || v.Next.InWindow || !strings.Contains(v.Tip, "预估区间 01-26 至 01-30") {
		t.Fatalf("未开始的区间：%+v", v)
	}
}

// 取不到（安全类）：不隐藏，写“财报日暂时取不到”、几点起失败和上次取到的日期；风险提示照上次的日期给并注明。
func TestBuildUSEarningsViewFailed(t *testing.T) {
	failed := store.IntlFetchState{Status: store.IntlFetchFailed, Reason: "插件的上游暂时不可用", FailedSince: "2027-01-22T13:05:00Z"}
	v := buildUSEarningsView(usEarningsView{}, failed, []store.IntlEvent{earnRow("2027-01-28", "amc", earnBool(true))}, earnNow)
	if !v.Failed || v.Badge != "财报日暂时取不到 · 上次取到 01-28（预估）" {
		t.Fatalf("badge: %q", v.Badge)
	}
	for _, want := range []string{"01-22 21:05 起失败", "原因：插件的上游暂时不可用", "上次取到：2027-01-28（预估，Yahoo，01-20 取）"} {
		if !strings.Contains(v.Tip, want) {
			t.Fatalf("悬停应含 %q：%s", want, v.Tip)
		}
	}
	if !strings.Contains(v.RiskNote, "这是上次取到的日期") || v.FailedSince != failed.FailedSince || v.Reason != failed.Reason {
		t.Fatalf("risk 与状态字段：%+v", v)
	}
	v = buildUSEarningsView(usEarningsView{}, failed, nil, earnNow)
	if v.Badge != "财报日暂时取不到" || !strings.Contains(v.Tip, "01-22 21:05 起失败） · 之前没有取到过") || v.RiskNote != "" {
		t.Fatalf("从没取到过：%+v", v)
	}
	failed.LastOKAt = "2027-01-15T10:00:00Z"
	v = buildUSEarningsView(usEarningsView{}, failed, nil, earnNow)
	if v.Badge != "财报日暂时取不到" || !strings.Contains(v.Tip, "上次查到时没有未来的财报日（01-15 查）") || v.LastOKAt != failed.LastOKAt {
		t.Fatalf("查到过但没有未来日期：%+v", v)
	}
	if !usEarningsStale("", earnNow) || !usEarningsStale(earnNow.Add(-31*time.Hour).UTC().Format(time.RFC3339), earnNow) ||
		usEarningsStale(earnNow.Add(-2*time.Hour).UTC().Format(time.RFC3339), earnNow) {
		t.Fatal("超过 30 小时算过期")
	}
}

// 北京时间的说法：盘后在北京是次日清晨（冬令时 05:00、夏令时 04:00），盘前是当天晚上；事件日历按北京日期排。
func TestUSEarningsBeijingLabels(t *testing.T) {
	cases := []struct{ date, timing, label, day string }{
		{"2027-01-28", "amc", "北京 01-29 清晨", "2027-01-29"},
		{"2027-07-29", "amc", "北京 07-30 清晨", "2027-07-30"},
		{"2027-01-28", "bmo", "北京 01-28 晚上", "2027-01-28"},
		{"2027-07-29", "bmo", "北京 07-29 晚上", "2027-07-29"},
		{"2027-01-28", "", "", "2027-01-29"},
	}
	for _, c := range cases {
		if got := usBeijingLabel(c.date, c.timing); got != c.label {
			t.Errorf("%s %s 标签：%q，应为 %q", c.date, c.timing, got, c.label)
		}
		if got := usCalendarDay(c.date, c.timing); got != c.day {
			t.Errorf("%s %s 日历日：%q，应为 %q", c.date, c.timing, got, c.day)
		}
	}
}

type webFakeUSEarn struct{ webFakeUS }

func (webFakeUSEarn) Name() string { return "fake-us-earn" }
func (webFakeUSEarn) Events(_ context.Context, _ string, symbols []string) (ds.MarketEvents, error) {
	return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{Pending: symbols}}, nil
}
func (webFakeUSEarn) Estimates(_ context.Context, _ string, symbols []string) (ds.MarketEstimates, error) {
	return ds.MarketEstimates{MarketBatchStatus: ds.MarketBatchStatus{Pending: symbols}}, nil
}

// 接口：财报日接口读库；事件日历（自选 + 持仓）并进自选美股的财报，A 股“全市场”与持仓范围不并。
func TestUSEarningsAPIAndCalendar(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	srv.now = func() time.Time { return earnNow }
	cookies := testAdminCookies(t, h)
	ctx := t.Context()

	// 没装插件：什么都没有
	w := do(h, http.MethodGet, "/api/us/earnings/AAPL", "", cookies, "")
	if body := usDecode(t, w.Body.String()); w.Code != http.StatusOK || body["badge"] != nil || body["status"] != "" {
		t.Fatalf("没装插件：%d %s", w.Code, w.Body)
	}

	f := webFakeUSEarn{}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "AAPL", NameCN: "苹果", Type: "stock"},
		{Market: "US", Symbol: "QQQ", NameCN: "纳指100ETF", Type: "etf"}}, earnNow); err != nil {
		t.Fatal(err)
	}
	calendarChecks := func() map[string]any {
		t.Helper()
		res := do(h, http.MethodGet, "/api/calendar/events", "", cookies, "")
		return usDecode(t, res.Body.String())["checks"].(map[string]any)
	}
	if checks := calendarChecks(); len(checks) != 0 {
		t.Fatalf("已装插件但没有美股自选时，不应显示美股检查：%v", checks)
	}
	for _, sym := range []string{"AAPL", "QQQ"} {
		if err := st.WatchStock(ctx, store.SecUS, sym, earnNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.ReplaceIntlEarnings(ctx, "US", "AAPL", "2027-01-22", []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28", Timing: "amc", Estimated: earnBool(true), Source: "yahoo"}}, earnNow); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlDatasetEvents, store.IntlFetchOK, "", "", earnNow); err != nil {
		t.Fatal(err)
	}

	w = do(h, http.MethodGet, "/api/us/earnings/AAPL", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if body["badge"] != "6 天后财报 · 预估" || body["riskNote"] == nil || body["ensuring"] != nil {
		t.Fatalf("earnings: %s", w.Body)
	}
	w = do(h, http.MethodGet, "/api/us/earnings/QQQ", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["status"] != "none" || body["badge"] != nil {
		t.Fatalf("ETF 没有财报：%s", w.Body)
	}
	if w := do(h, http.MethodGet, "/api/us/earnings/600519", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("A 股代码：%d", w.Code)
	}

	w = do(h, http.MethodGet, "/api/calendar/events", "", cookies, "")
	if checks := calendarChecks(); len(checks) != 1 || checks["us"] == nil {
		t.Fatalf("只有美股自选时应只显示美股检查：%v", checks)
	}
	var found map[string]any
	for _, it := range usDecode(t, w.Body.String())["items"].([]any) {
		if m := it.(map[string]any); m["kind"] == "us" {
			found = m
		}
	}
	if found == nil || found["code"] != "AAPL" || found["name"] != "苹果" || found["type"] != usEarningsTypeCal ||
		found["date"] != "2027-01-29" || found["dateLabel"] != "美东 01-28" || !strings.Contains(found["title"].(string), "北京 01-29 清晨") {
		t.Fatalf("事件日历应并进 AAPL 财报（北京日期排序、美东日期展示）：%v", found)
	}
	// 预估区间已开始、还没结束（美东 01-20 至 01-24，北京今天 01-23）：日历里排在今天，日期列写整个区间；报价头写“财报在预估区间内”
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "NVDA", NameCN: "英伟达", Type: "stock"}}, earnNow); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecUS, "NVDA", earnNow); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceIntlEarnings(ctx, "US", "NVDA", "2027-01-22", []ds.MarketEvent{{Symbol: "NVDA", Type: "earnings", Date: "2027-01-20", DateEnd: "2027-01-24", Estimated: earnBool(true), Source: "yahoo"}}, earnNow); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIntlFetchState(ctx, "US", "NVDA", store.IntlDatasetEvents, store.IntlFetchOK, "", "", earnNow); err != nil {
		t.Fatal(err)
	}
	var win map[string]any
	for _, it := range usDecode(t, do(h, http.MethodGet, "/api/calendar/events", "", cookies, "").Body.String())["items"].([]any) {
		if m := it.(map[string]any); m["code"] == "NVDA" {
			win = m
		}
	}
	if win == nil || win["date"] != "2027-01-23" || win["dateLabel"] != "美东 01-20 至 01-24" || win["title"] != "财报 · 预估在美东 01-20 至 01-24 之间" {
		t.Fatalf("区间内的财报在日历里排在今天：%v", win)
	}
	if body := usDecode(t, do(h, http.MethodGet, "/api/us/earnings/NVDA", "", cookies, "").Body.String()); body["badge"] != "财报在预估区间内 · 预估" || body["riskNote"] == nil {
		t.Fatalf("区间内报价头与风险提示：%v", body)
	}
	for _, path := range []string{"/api/calendar/events?scope=market", "/api/calendar/events?codes=600519"} {
		if w := do(h, http.MethodGet, path, "", cookies, ""); strings.Contains(w.Body.String(), `"AAPL"`) {
			t.Fatalf("%s 不应有美股：%s", path, w.Body)
		}
	}

	// 从没同步过的个股：后台补取一次，返回 ensuring
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "MSFT", NameCN: "微软", Type: "stock"}}, earnNow); err != nil {
		t.Fatal(err)
	}
	w = do(h, http.MethodGet, "/api/us/earnings/MSFT", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["ensuring"] != true || body["badge"] != nil {
		t.Fatalf("从没同步过：%s", w.Body)
	}

	// 插件卸载后：事件日历不再显示库里的美股旧行，财报日接口也什么都不给
	ds.UnregisterMarket(f.Name())
	if checks := calendarChecks(); len(checks) != 0 {
		t.Fatalf("插件卸载后日历不应显示美股检查：%v", checks)
	}
	if w := do(h, http.MethodGet, "/api/calendar/events", "", cookies, ""); strings.Contains(w.Body.String(), `"AAPL"`) {
		t.Fatalf("插件卸载后日历不应有美股：%s", w.Body)
	}
	if body := usDecode(t, do(h, http.MethodGet, "/api/us/earnings/AAPL", "", cookies, "").Body.String()); body["badge"] != nil {
		t.Fatalf("插件卸载后不给标签：%v", body)
	}
}
