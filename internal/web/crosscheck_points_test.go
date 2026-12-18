package web

import (
	"net/http"
	"testing"
)

// T3 收尾：指定日期核对与按点补开高低的参数校验（不启动任务）。
func TestCrossCheckPointsValidation(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	ck := testAdminCookies(t, h)
	for _, c := range []struct {
		path, body string
	}{
		{"/api/jobs/crosscheck", `{"codes":["600000"],"points":[{"code":"600000","date":"2019-06-19"}]}`},
		{"/api/jobs/crosscheck", `{"points":[{"code":"60000","date":"2019-06-19"}]}`},
		{"/api/jobs/crosscheck", `{"points":[{"code":"600000","date":"2019/06/19"}]}`},
		{"/api/jobs/ohlc-fill", `{"points":[{"code":"600000","date":"2019-06-19"}]}`},
		{"/api/jobs/ohlc-fill", `{"source":"ths-finance","points":[]}`},
	} {
		if w := do(h, http.MethodPost, c.path, c.body, ck, "http://localhost"); w.Code != http.StatusBadRequest {
			t.Fatalf("%s %s：想要 400，实际 %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
}
