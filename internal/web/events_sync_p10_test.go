package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type webFakeEvents struct{ fail bool }

func (f webFakeEvents) Fetch(_ context.Context, kind events.Kind, _ events.Query) ([]events.Event, error) {
	if f.fail || kind == events.KindSurvey {
		return nil, errors.New("http 403")
	}
	if kind == events.KindAppointment {
		return nil, nil
	}
	return []events.Event{{Kind: kind, Code: "600519", Name: "贵州茅台", Date: time.Now().In(ds.Shanghai).Format(time.DateOnly), Title: kind.Label() + "：示例"}}, nil
}

func newEventsServer(t *testing.T, fetch job.EventFetcher) (http.Handler, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	opt := Options{PasswordHash: string(hash)}
	if fetch != nil {
		opt.Events = job.NewEventSyncer(st, fetch)
	}
	return New(opt, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler(), st
}

func TestEmptyWatchCalendarDoesNotShowMarketEvents(t *testing.T) {
	h, st := newEventsServer(t, nil)
	now := time.Now()
	event := store.CorporateEvent{Kind: store.SecStock, Code: "600519", Date: now.Format(time.DateOnly), Type: "lockup", Title: "解禁", Source: "csv"}
	if err := st.ImportCorporateEvents(t.Context(), []store.CorporateEvent{event}, now); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	w := do(h, http.MethodGet, "/api/calendar/events", "", cookies, "")
	var res struct {
		Items  []map[string]any                  `json:"items"`
		Checks map[string]job.EventCalendarCheck `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || len(res.Items) != 0 || len(res.Checks) != 0 {
		t.Fatalf("空自选误用全市场或 CSV 更新时间：%v %v", res, err)
	}
	// 只持有、没有加入自选时仍应列出持仓事件，但不展示自选检查提示。
	if _, err := st.SavePortfolio(t.Context(), store.Portfolio{Items: []store.PortfolioItem{{Kind: store.SecStock, Code: event.Code}}}, now); err != nil {
		t.Fatal(err)
	}
	w = do(h, http.MethodGet, "/api/calendar/events", "", cookies, "")
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || len(res.Items) != 1 || len(res.Checks) != 0 {
		t.Fatalf("仅持仓应保留事件，不显示自选检查：%v %v", res, err)
	}
}

func TestEventsSyncEndpointP10(t *testing.T) {
	h, st := newEventsServer(t, webFakeEvents{})
	cookies := testAdminCookies(t, h)
	if w := do(h, http.MethodPost, "/api/events/sync", `{}`, nil, "http://mt.local"); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401: %d", w.Code)
	}
	if w := do(h, http.MethodPost, "/api/events/sync", `{"scope":"all"}`, cookies, "http://mt.local"); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 scope: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/events/sync", `{"kinds":["bogus"]}`, cookies, "http://mt.local"); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 kind: %d %s", w.Code, w.Body)
	}
	if err := st.WatchStock(t.Context(), store.SecStock, "600519", time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodPost, "/api/events/sync", `{"scope":"watchlist"}`, cookies, "http://mt.local")
	if w.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", w.Code, w.Body)
	}
	var rep job.EventSyncReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || rep.Inserted != 4 || len(rep.Kinds) != len(events.AllKinds) {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if w := do(h, http.MethodPost, "/api/events/sync", ``, cookies, "http://mt.local"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("冷却期应 429: %d", w.Code)
	}
	cal := do(h, http.MethodGet, "/api/calendar/events", "", cookies, "")
	var body struct {
		SyncAvailable bool             `json:"syncAvailable"`
		Items         []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(cal.Body.Bytes(), &body); err != nil || !body.SyncAvailable || len(body.Items) != 4 {
		t.Fatalf("calendar: %s err=%v", cal.Body, err)
	}
	var checks struct {
		Checks map[string]job.EventCalendarCheck `json:"checks"`
	}
	if err := json.Unmarshal(cal.Body.Bytes(), &checks); err != nil || len(checks.Checks) != 1 || checks.Checks["cn"].CheckedAt == "" || checks.Checks["cn"].Verified {
		t.Fatalf("一类失败和美股未启用都不能算核实：%+v %v", checks, err)
	}
}

func TestEventsSyncEndpointUnavailableAndAllFailed(t *testing.T) {
	h, _ := newEventsServer(t, nil)
	if w := do(h, http.MethodPost, "/api/events/sync", `{}`, testAdminCookies(t, h), "http://mt.local"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("未启用应 503: %d", w.Code)
	}
	h2, _ := newEventsServer(t, webFakeEvents{fail: true})
	w := do(h2, http.MethodPost, "/api/events/sync", `{"scope":"market"}`, testAdminCookies(t, h2), "http://mt.local")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("全部失败应 502: %d %s", w.Code, w.Body)
	}
}

func TestCalendarReminderSwitch(t *testing.T) {
	h, _ := newEventsServer(t, webFakeEvents{})
	cookies := testAdminCookies(t, h)
	for _, tc := range []struct {
		method, body string
		code         int
		enabled      bool
	}{
		{"GET", "", 200, false}, {"PUT", `{}`, 400, false}, {"PUT", `{"enabled":true}`, 200, true}, {"GET", "", 200, true}, {"PUT", `{"enabled":false}`, 200, false},
	} {
		w := do(h, tc.method, "/api/calendar/reminders", tc.body, cookies, "http://mt.local")
		var res struct {
			Enabled *bool `json:"enabled"`
		}
		if w.Code != tc.code || tc.code == 200 && (json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Enabled == nil || *res.Enabled != tc.enabled) {
			t.Fatalf("提醒开关 %s %s: %d %s", tc.method, tc.body, w.Code, w.Body)
		}
	}
}

func TestCalendarReminderDistance(t *testing.T) {
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	event := store.CorporateEvent{Source: store.CorporateEventSource, Type: "lockup", Date: "2026-12-28"}
	if got := eventTradingLabel(store.TradingCalendar{event.Date: true}, now, event); got != "2026-12-28 · 1 个交易日后" || eventTradingLabel(nil, now, event) != "" {
		t.Fatalf("周五至周一：%s", got)
	}
}

func TestAppointmentWeekendLabel(t *testing.T) {
	now := time.Date(2026, 10, 29, 8, 0, 0, 0, time.UTC)
	event := store.CorporateEvent{Source: store.CorporateEventSource, Type: "appointment", Date: "2026-10-31"}
	if got := eventTradingLabel(store.TradingCalendar{"2026-10-30": true}, now, event); got != "2026-10-31 · 前一交易日 10-30" || eventTradingLabel(nil, now, event) != "" {
		t.Fatalf("周六披露：%s", got)
	}
	event.Type = "report_published"
	if eventTradingLabel(store.TradingCalendar{"2026-10-30": true}, now, event) != "" {
		t.Fatal("实披不倒计时")
	}
}

func TestAppointmentMyDay(t *testing.T) {
	now := time.Date(2026, 10, 15, 19, 0, 0, 0, ds.Shanghai)
	reasons := eventReasons([]store.CorporateEvent{{Code: "600605", Date: "2026-10-16", Type: "report_published"}, {Code: "600519", Date: "2026-10-31", Type: "appointment"}}, now)
	if len(reasons["600605"]) != 0 || len(reasons["600519"]) != 1 || reasons["600519"][0].Text != "10-31 财报预约" {
		t.Fatal(reasons)
	}
}

func TestAppointmentCalendarAndMyDay(t *testing.T) {
	n, reasons := calendarAndMyDay(t, func(st *store.Store, now time.Time) {
		ctx := t.Context()
		if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
			t.Fatal(err)
		}
		day := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }
		if err := st.ImportCorporateEvents(ctx, []store.CorporateEvent{{Code: "600519", Kind: store.SecStock, Type: "lockup", Date: day(1), Title: "解禁", Source: "csv"}}, now); err != nil {
			t.Fatal(err)
		}
		rows := []store.ReportAppointment{
			{Code: "600519", Period: "2026-12-31", Type: "4", Current: day(2), Title: "贵州茅台 财报：2026 年报"},
			{Code: "600519", Period: "2027-03-31", Type: "1", Current: day(3), Title: "贵州茅台 财报：2027 一季报"},
			{Code: "600519", Period: "2027-06-30", Type: "2", Current: day(3), Title: "贵州茅台 财报：2027 半年报"},
		}
		if _, _, err := st.SaveAppointments(ctx, rows, now); err != nil {
			t.Fatal(err)
		}
	})
	got := reasons["600519"]
	if n != 4 || len(got) != 3 {
		t.Fatalf("日历=%d 今日=%+v", n, got)
	}
	var annual, combined bool
	for _, r := range got {
		if strings.Contains(r.Text, "年报") && !strings.Contains(r.Text, "半年报") {
			annual = true
		}
		if strings.Contains(r.Text, "一季报") && strings.Contains(r.Text, "半年报") {
			combined = true
		}
	}
	if !annual || !combined {
		t.Fatal(got)
	}
}

func TestAppointmentPublishedNotUpcoming(t *testing.T) {
	srv, st, _, _ := newCloudTestServer(t)
	srv.tdxMonitor = nil
	now := srv.now().In(ds.Shanghai)
	date := now.AddDate(0, 0, 1).Format(time.DateOnly)
	if _, _, err := st.SaveAppointments(t.Context(), []store.ReportAppointment{{Code: "600519", Period: "2026-09-30", Type: "3", Current: date, Actual: date, Published: true, Title: "三季报已披露"}}, now); err != nil {
		t.Fatal(err)
	}
	got := srv.gatherStockDiag(t.Context(), "600519")
	if len(got.Upcoming) != 0 || len(got.Past) != 1 {
		t.Fatalf("已披露报告应归入历史：%+v / %+v", got.Upcoming, got.Past)
	}
}

func TestAppointmentWeekendInAllCalendarScopes(t *testing.T) {
	srv, st, h, cookies := newCloudTestServer(t)
	ctx := t.Context()
	now := srv.now().In(ds.Shanghai)
	first := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, ds.Shanghai)
	var days []store.CalendarDay
	var sat time.Time
	for d := first; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		days = append(days, store.CalendarDay{Date: d.Format(time.DateOnly), Open: d.Weekday() != time.Saturday && d.Weekday() != time.Sunday})
		if d.Day() > 7 && d.Weekday() == time.Saturday && sat.IsZero() {
			sat = d
		}
	}
	if _, err := st.ApplyOfficialCalendar(ctx, days, "test", now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	day := sat.Format(time.DateOnly)
	if _, _, err := st.SaveAppointments(ctx, []store.ReportAppointment{{Code: "600519", Period: "2026-12-31", Type: "4", Current: day, Title: "贵州茅台 年报"}}, now); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "?scope=market", "?codes=600519"} {
		data := getJSON(t, h, cookies, "/api/calendar/events"+q).(map[string]any)
		items := data["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["dateLabel"] != day+" · 前一交易日 "+sat.AddDate(0, 0, -1).Format("01-02") {
			t.Errorf("%s %+v", q, items)
		}
	}
}
