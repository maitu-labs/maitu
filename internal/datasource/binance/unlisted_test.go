package binance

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

// 币安只有 400 且 code=-1121 才算“交易对不存在”；其它 400（-1120 周期非法、-1100 非法字符）照常是普通错误。现货、永续 K 线都认。
func TestNotListedOnlyFor1121(t *testing.T) {
	for _, c := range []struct {
		body string
		want bool
	}{
		{`{"code":-1121,"msg":"Invalid symbol."}`, true},
		{`{"code":-1120,"msg":"Invalid interval."}`, false},
		{`{"code":-1100,"msg":"Illegal characters found in parameter 'startTime'"}`, false},
		{`not json`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, c.body)
		}))
		s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: time.Now, perpBase: srv.URL}
		now := time.Now().UnixMilli()
		_, err := s.Klines(context.Background(), "OKBUSDT", "1h", now-3*3600_000, now)
		if err == nil || errors.Is(err, ds.ErrSymbolNotListed) != c.want {
			t.Errorf("现货 %s：err=%v want 没上架=%v", c.body, err, c.want)
		}
		var he *ds.HTTPError
		if !errors.As(err, &he) || he.Status != 400 {
			t.Errorf("仍应能取到原始 HTTPError：%v", err)
		}
		_, err = s.PerpKlines(context.Background(), "OKBUSDT", "1h", now-3*3600_000, now)
		if err == nil || errors.Is(err, ds.ErrSymbolNotListed) != c.want {
			t.Errorf("永续 %s：err=%v want 没上架=%v", c.body, err, c.want)
		}
		srv.Close()
	}
}
