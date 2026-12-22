package okx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// OKX 业务码 51001 算“交易对不存在”：实测是 HTTP 200 加 code=51001，HTTP 400 加同样业务码也认；其它业务码不算。
func TestOKXNotListed51001(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   bool
	}{
		{200, `{"code":"51001","data":[],"msg":"Instrument ID, Instrument ID code, or Spread ID doesn't exist."}`, true},
		{400, `{"code":"51001","data":[],"msg":"Instrument ID doesn't exist."}`, true},
		{200, `{"code":"50011","data":[],"msg":"Too Many Requests"}`, false},
		{400, `{"code":"51000","data":[],"msg":"Parameter bar error"}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			fmt.Fprint(w, c.body)
		}))
		s := &Source{base: srv.URL, http: srv.Client(), now: time.Now}
		now := time.Now().UnixMilli()
		_, err := s.Klines(context.Background(), "FOOUSDT", "1h", now-3*3600_000, now)
		if err == nil || errors.Is(err, ds.ErrSymbolNotListed) != c.want {
			t.Errorf("现货 HTTP %d %s：err=%v want 没上架=%v", c.status, c.body, err, c.want)
		}
		_, err = s.PerpKlines(context.Background(), "FOOUSDT", "1h", now-3*3600_000, now)
		if err == nil || errors.Is(err, ds.ErrSymbolNotListed) != c.want {
			t.Errorf("永续 HTTP %d %s：err=%v want 没上架=%v", c.status, c.body, err, c.want)
		}
		srv.Close()
	}
}
