package eastmoney

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestSecuCode(t *testing.T) {
	for code, want := range map[string]string{"600519": "600519.SH", "000001": "000001.SZ", "300750": "300750.SZ", "920122": "920122.BJ", "510300": "510300.SH", "abc": ""} {
		if got := SecuCode(code); got != want {
			t.Errorf("SecuCode(%q) = %q, want %q", code, got, want)
		}
	}
}

// 东财 F10 公司概况给的是不带交易所临时前缀的完整简称：一次请求批量查，按代码返回。
func TestShortNamesBatchRequest(t *testing.T) {
	var filter, report string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		filter, report = r.URL.Query().Get("filter"), r.URL.Query().Get("reportName")
		_, _ = w.Write([]byte(`{"result":{"pages":1,"data":[{"SECUCODE":"600519.SH","SECURITY_NAME_ABBR":"贵州茅台"},{"SECUCODE":"920122.BJ","SECURITY_NAME_ABBR":"中纺标"},{"SECUCODE":"000001.SZ","SECURITY_NAME_ABBR":""}],"count":3},"success":true,"code":0}`))
	}))
	defer srv.Close()
	got, err := ShortNames(context.Background(), rewriteClient(srv.URL), &ds.Pacer{Name: "东财"}, []string{"600519", "920122", "000001", "bad"})
	if err != nil {
		t.Fatal(err)
	}
	if report != "RPT_F10_BASIC_ORGINFO" || filter != `(SECUCODE in ("600519.SH","920122.BJ","000001.SZ"))` {
		t.Fatalf("request report=%q filter=%q", report, filter)
	}
	if len(got) != 2 || got["600519"] != "贵州茅台" || got["920122"] != "中纺标" {
		t.Fatalf("names = %v", got)
	}
}

func TestParseShortNamesEmptyAndError(t *testing.T) {
	if got, err := ParseShortNames([]byte(`{"result":null,"success":false,"message":"返回数据为空","code":9201}`)); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	if _, err := ParseShortNames([]byte(`{"result":null,"success":false,"message":"bad","code":9999}`)); err == nil || !strings.Contains(err.Error(), "9999") {
		t.Fatalf("error: %v", err)
	}
}

// 被限流（429）后进入东财共用熔断：同一 Pacer 的后续请求不再打到服务端。
func TestShortNamesSharesEastmoneyCooldown(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	gate := &ds.Pacer{Name: "东财", Cooldown: time.Minute}
	c := rewriteClient(srv.URL)
	if _, err := ShortNames(context.Background(), c, gate, []string{"600519"}); !ds.IsBlocked(err) {
		t.Fatalf("want blocked, got %v", err)
	}
	if _, err := ShortNames(context.Background(), c, gate, []string{"600519"}); err == nil {
		t.Fatal("cooldown should reject the second request")
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
}
