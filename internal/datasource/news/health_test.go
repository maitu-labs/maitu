package news

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func healthFor(t *testing.T, rawURL string) ds.SourceHealth {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range ds.SourceHealthSnapshot() {
		if h.Host == u.Host {
			return h
		}
	}
	return ds.SourceHealth{}
}

func TestFetchRecordsSourceHealth(t *testing.T) {
	status, body := http.StatusOK, `{"data":{"fastNewsList":[],"sortEnd":"1"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	src := &Source{name: "eastmoney_101", endpoint: srv.URL + "/list", client: srv.Client()}

	if _, _, err := src.Fetch(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	h := healthFor(t, srv.URL)
	if h.Requests != 1 || h.Successes != 1 || h.Failures != 0 || h.LastStatus != http.StatusOK {
		t.Fatalf("after success: %+v", h)
	}

	status = http.StatusForbidden
	if _, _, err := src.Fetch(t.Context(), ""); err == nil {
		t.Fatal("403 should fail")
	}
	h = healthFor(t, srv.URL)
	if h.Requests != 2 || h.Failures != 1 || h.Forbidden != 1 || h.LastStatus != http.StatusForbidden {
		t.Fatalf("after 403: %+v", h)
	}

	status, body = http.StatusOK, `not json`
	if _, _, err := src.Fetch(t.Context(), ""); err == nil {
		t.Fatal("garbage body should fail")
	}
	h = healthFor(t, srv.URL)
	if h.Requests != 3 || h.Failures != 2 || h.LastStatus != http.StatusOK {
		t.Fatalf("after parse failure: %+v", h)
	}
}

func TestFetchRecordsTransportFailureButNotCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	endpoint := srv.URL + "/rss"
	srv.Close() // 端口已关闭：连接失败
	src := &Source{name: "coindesk_rss", endpoint: endpoint, client: &http.Client{Timeout: 2 * time.Second}}
	if _, _, err := src.Fetch(t.Context(), ""); err == nil {
		t.Fatal("closed server should fail")
	}
	if h := healthFor(t, endpoint); h.Requests != 1 || h.Failures != 1 || h.LastStatus != 0 {
		t.Fatalf("transport failure: %+v", h)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src.last = time.Time{}
	_, _, _ = src.Fetch(ctx, "")
	if h := healthFor(t, endpoint); h.Requests != 1 {
		t.Fatalf("cancelled request was counted: %+v", h)
	}
}

func TestBuiltinSourcesCoverElevenHosts(t *testing.T) {
	hosts := map[string]bool{}
	for _, s := range NewBuiltin(nil) {
		endpoint := ""
		switch src := s.(type) {
		case *Source:
			endpoint = src.endpoint
		case *clsSource:
			endpoint = src.endpoint
		case *cninfoNoticeSource:
			endpoint = src.client.QueryURL
		default:
			t.Fatalf("unexpected builtin source type %T", s)
		}
		u, err := url.Parse(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		hosts[u.Host] = true
	}
	// P10-A2：新增财联社（www.cls.cn）与巨潮（www.cninfo.com.cn）
	if len(hosts) != 11 {
		t.Fatalf("builtin news hosts = %d (%v), want 11 distinct source-health rows", len(hosts), hosts)
	}
}

func TestTHSPublicFeedHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != ds.UserAgent || r.Referer() != "https://news.10jqka.com.cn/" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"id":"12","title":"快讯","ctime":"1798245518"}]}}`))
	}))
	defer srv.Close()
	for _, source := range NewBuiltin(srv.Client()) {
		if source.Name() == "ths_724" {
			source.(*Source).endpoint = srv.URL
			items, _, err := source.Fetch(t.Context(), "")
			if err != nil || len(items) != 1 || items[0].TS != 1798245518000 {
				t.Fatalf("items=%+v err=%v", items, err)
			}
			return
		}
	}
	t.Fatal("missing ths_724")
}

func TestNewsRetryAfterHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "86400")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	cls := newCLS(srv.Client())
	cls.endpoint = srv.URL
	for _, src := range []ds.NewsSource{cls, &Source{name: "coindesk_rss", endpoint: srv.URL, client: srv.Client()}} {
		_, _, err := src.Fetch(t.Context(), "")
		var he *ds.HTTPError
		if !errors.As(err, &he) || he.Status != 429 || he.RetryAfter != "86400" {
			t.Fatalf("%s lost Retry-After: %v", src.Name(), err)
		}
	}
}
