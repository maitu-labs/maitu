package events

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func fixtureServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	files := map[string]string{
		"RPT_PUBLIC_BS_APPOIN":     "appointment.json",
		"RPT_PUBLIC_OP_NEWPREDICT": "forecast.json", "RPT_LIFT_STAGE": "lockup.json", "RPT_SHARE_HOLDER_INCREASE": "holder.json",
		"RPTA_WEB_GETHGLIST_NEW": "buyback.json", "RPT_ORG_SURVEYNEW": "survey.json",
	}
	var filters []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		filters = append(filters, q.Get("reportName")+"|"+q.Get("filter")+"|"+q.Get("sortColumns"))
		body, err := os.ReadFile("testdata/" + files[q.Get("reportName")])
		if err != nil {
			http.Error(w, "x", 500)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &filters
}

func testClient(srv *httptest.Server) *Client {
	c := New(srv.Client())
	c.BaseURL = srv.URL + "/api/data/v1/get"
	c.Pacer = &ds.Pacer{Name: "测试", Cooldown: time.Minute}
	return c
}

func TestFetchAllKindsFromFixtures(t *testing.T) {
	srv, filters := fixtureServer(t)
	c := testClient(srv)
	q := Query{From: "2026-11-01", To: "2027-12-31", Limit: 500}
	for _, k := range AllKinds {
		evs, err := c.Fetch(context.Background(), k, q)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if len(evs) == 0 {
			t.Fatalf("%s: no events", k)
		}
		for _, e := range evs {
			if e.Kind != k || len(e.Code) != 6 || e.Date < "2026-11-01" || !strings.HasPrefix(e.Title, k.Label()[:6]) && k != KindHolder {
				t.Fatalf("%s bad event %+v", k, e)
			}
			if strings.ContainsAny(e.Title, "<>") {
				t.Fatalf("应为纯文本 %q", e.Title)
			}
		}
	}
	joined := strings.Join(*filters, "\n")
	for _, want := range []string{
		"RPT_PUBLIC_OP_NEWPREDICT|(NOTICE_DATE>='2026-11-01')(NOTICE_DATE<='2027-12-31')|NOTICE_DATE,SECURITY_CODE,REPORT_DATE,PREDICT_FINANCE_CODE",
		`RPT_ORG_SURVEYNEW|(IS_SOURCE="1")(NUMBERNEW="1")(NOTICE_DATE>='2026-11-01')`,
		"RPTA_WEB_GETHGLIST_NEW||UPD,DIM_SCODE,REPURCODE",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing request %q in\n%s", want, joined)
		}
	}
}

func TestForecastTitleAndHolderSign(t *testing.T) {
	srv, _ := fixtureServer(t)
	c := testClient(srv)
	evs, err := c.Fetch(context.Background(), KindForecast, Query{From: "2026-11-01"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(evs[0].Title, "业绩预告（2026年报）") || !strings.Contains(evs[0].Title, "%") {
		t.Fatalf("title=%q", evs[0].Title)
	}
	h, err := c.Fetch(context.Background(), KindHolder, Query{From: "2026-11-01"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h[0].Title, "股东减持：") || !strings.Contains(h[0].Title, "2448.6 万股") {
		t.Fatalf("holder title=%q", h[0].Title)
	}
}

func TestStrictPagingAndValidation(t *testing.T) {
	var body atomic.Value
	var status atomic.Int32
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := status.Load(); s != 200 {
			w.WriteHeader(int(s))
			return
		}
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	defer srv.Close()
	c := testClient(srv)
	ctx := context.Background()
	q := Query{From: "2026-12-01", Limit: 100}
	row := `{"SECURITY_CODE":"600519","SECURITY_NAME_ABBR":"x","NOTICE_DATE":"2026-12-02 00:00:00","SUM":3}`
	cases := map[string]string{
		"错误码":      `{"code":9501,"message":"排序字段和顺序数量不一致"}`,
		"非JSON":    `<html>`,
		"缺分页":      `{"code":0,"result":{"data":[` + row + `]}}`,
		"条数不符":     `{"code":0,"result":{"pages":1,"count":2,"data":[` + row + `]}}`,
		"重复行":      `{"code":0,"result":{"pages":1,"count":2,"data":[` + row + `,` + row + `]}}`,
		"日期越界":     `{"code":0,"result":{"pages":1,"count":1,"data":[{"SECURITY_CODE":"600519","NOTICE_DATE":"2026-11-02 00:00:00"}]}}`,
		"data不是对象": `{"code":0,"result":{"pages":1,"count":1,"data":[1]}}`,
	}
	for name, b := range cases {
		body.Store(b)
		if _, err := c.Fetch(ctx, KindSurvey, q); err == nil {
			t.Errorf("%s 应报错", name)
		}
	}
	body.Store(`{"code":9201,"message":"返回数据为空"}`)
	if evs, err := c.Fetch(ctx, KindSurvey, q); err != nil || len(evs) != 0 {
		t.Fatalf("9201 第一页应为确实没有: %v %v", evs, err)
	}
	body.Store(`{"code":0,"result":{"pages":1,"count":1,"data":[` + row + `]}}`)
	if _, err := c.Fetch(ctx, KindSurvey, Query{From: "2026-12-01", Code: "000001"}); err == nil {
		t.Fatal("代码不符应报错")
	}
	body.Store(`{"code":0,"result":{"pages":1,"count":1,"data":[{"SECURITY_CODE":"600519","NOTICE_DATE":"2026-12-02","DIRECTION":"减持","CHANGE_NUM_SYMBOL":5}]}}`)
	if _, err := c.Fetch(ctx, KindHolder, q); err == nil {
		t.Fatal("方向与符号不一致应报错")
	}
	for _, bad := range []Query{{From: "2026/12/01"}, {From: "2026-12-05", To: "2026-12-01"}, {Code: "60051"}} {
		if _, err := c.Fetch(ctx, KindSurvey, bad); err == nil {
			t.Errorf("%+v 应报错", bad)
		}
	}
	if _, err := c.Fetch(ctx, Kind("x"), q); err == nil {
		t.Fatal("未知类型应报错")
	}
	status.Store(403)
	if _, err := c.Fetch(ctx, KindSurvey, q); err == nil {
		t.Fatal("403 应报错")
	}
	status.Store(200)
	if _, err := c.Fetch(ctx, KindSurvey, q); err == nil || !strings.Contains(err.Error(), "暂停") {
		t.Fatalf("被拒后应熔断，got %v", err)
	}
}

func TestMultiPageStrict(t *testing.T) {
	var page atomic.Int32
	var lastSize atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := page.Add(1)
		lastSize.Store(r.URL.Query().Get("pageSize"))
		if n == 1 {
			_, _ = w.Write([]byte(`{"code":0,"result":{"pages":2,"count":3,"data":[{"SECURITY_CODE":"600001","NOTICE_DATE":"2026-12-03"},{"SECURITY_CODE":"600002","NOTICE_DATE":"2026-12-03"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"result":{"pages":2,"count":3,"data":[{"SECURITY_CODE":"600003","NOTICE_DATE":"2026-12-02"}]}}`))
	}))
	defer srv.Close()
	c := testClient(srv)
	evs, err := c.Fetch(context.Background(), KindSurvey, Query{From: "2026-12-01", Limit: 2})
	if err != nil || len(evs) != 2 || page.Load() != 1 {
		t.Fatalf("超过上限应截断在第一页: evs=%d err=%v pages=%d", len(evs), err, page.Load())
	}
	if lastSize.Load() != "2" {
		t.Fatalf("pageSize=%v", lastSize.Load())
	}
	page.Store(0)
	c2 := testClient(srv)
	if _, err := c2.Fetch(context.Background(), KindSurvey, Query{From: "2026-12-01", Limit: 3}); err == nil {
		// limit 3 → pageSize 3，第 1 页只有 2 条且非末页，应报错
		t.Fatal("非末页不满页应报错")
	}
}

func TestLockupFloat(t *testing.T) {
	// 301295 美硕科技 2026-12-24 公告第四节：7140 万股解除限售，其中 5355.0002 万股转高管锁定。
	for _, tt := range []struct {
		code                string
		added, after, total any
		want                string
	}{
		{"301295", 1784.9998, 4724.9998, 7140.0, "预计新增流通 1784.9998 万股（占原流通 60.71%），解除限售 7140 万股"},
		{"603004", 17664.0, 23552.0, 17664.0, "预计新增流通 17664 万股（占原流通 300%），解除限售 17664 万股"},
		{"300404", 0.0, nil, 1175.9601, "预计新增流通 0 万股，解除限售 1175.9601 万股"},
		{"000001", nil, 500.0, 10.0, "解除限售 10 万股"},
		{"000001", 0.0001, 0.0001, nil, "预计新增流通 0.0001 万股"},
		{"000001", "-", "NaN", -1.0, ""},
	} {
		row := map[string]any{"SECURITY_CODE": tt.code, "FREE_DATE": "2026-12-28", "CURRENT_FREE_SHARES": tt.added, "FREE_SHARES": tt.after, "ABLE_FREE_SHARES": tt.total, "ALIFT_MARKET_CAP": 178642.8, "FREE_SHARES_TYPE": "首发"}
		ev, err := normalize(KindLockup, []map[string]any{row}, Query{})
		want := "限售解禁"
		if tt.want != "" {
			want += "：" + tt.want
		}
		want += "（首发）"
		if err != nil || len(ev) != 1 || ev[0].Title != want {
			t.Errorf("%s got %+v, %v want %s", tt.code, ev, err, want)
		}
	}
	if _, err := normalize(KindLockup, []map[string]any{{"SECURITY_CODE": "bad", "FREE_DATE": "2026-12-28"}}, Query{}); err == nil {
		t.Fatal("异常行不能静默丢弃后覆盖本地数据")
	}
}

func TestAppointmentPublicSamples(t *testing.T) {
	rows := []map[string]any{
		{"SECURITY_CODE": "600605", "SECURITY_NAME_ABBR": "汇通能源", "REPORT_TYPE": "3", "REPORT_DATE": "2026-09-30", "FIRST_APPOINT_DATE": "2026-10-20", "FIRST_CHANGE_DATE": "2026-10-16", "APPOINT_PUBLISH_DATE": "2026-10-16", "ACTUAL_PUBLISH_DATE": "2026-10-16", "IS_PUBLISH": "1"},
		{"SECURITY_CODE": "600519", "SECURITY_NAME_ABBR": "贵州茅台", "REPORT_TYPE": "3", "REPORT_DATE": "2026-09-30", "FIRST_APPOINT_DATE": "2026-10-31", "APPOINT_PUBLISH_DATE": "2026-10-31", "ACTUAL_PUBLISH_DATE": "2026-10-31", "IS_PUBLISH": "1"},
	}
	got, err := normalize(Kind("appointment"), rows, Query{})
	if err != nil || len(got) != 2 || !strings.Contains(got[0].Title, "已于 2026-10-16 披露（原 2026-10-20）") || !strings.Contains(got[1].Title, "已于 2026-10-31 披露") {
		t.Fatalf("实披记录：%+v %v", got, err)
	}
}

func TestAppointmentBatchRecheck(t *testing.T) {
	srv, filters := fixtureServer(t)
	c := testClient(srv)
	q := Query{Period: "2026-12-31", From: "2026-12-31", Codes: []string{"603196", "600519"}, Limit: 500}
	got, err := c.Fetch(t.Context(), KindAppointment, q)
	if err != nil || len(got) != 1 || got[0].Date != "2027-02-02" || got[0].Appointment.Published || !strings.Contains((*filters)[0], `(REPORT_DATE='2026-12-31')(SECURITY_CODE in ("603196","600519"))`) {
		t.Fatalf("%+v %v %v", got, err, *filters)
	}
	q.Codes = []string{"600519"}
	if _, err = c.Fetch(t.Context(), KindAppointment, q); err == nil {
		t.Fatal("未按代码返回应拒绝")
	}
	q.Codes = []string{"603196"}
	q.Limit = 1
	if _, err = c.Fetch(t.Context(), KindAppointment, q); err == nil {
		t.Fatal("触顶应拒绝")
	}
}
