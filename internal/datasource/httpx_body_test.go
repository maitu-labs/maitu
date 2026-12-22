package datasource

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 非 200 响应的 HTTPError 带上正文前 512 字节，供数据源识别交易所业务错误码；状态码与错误文字不变。
func TestHTTPErrorKeepsBodyPrefix(t *testing.T) {
	long := `{"code":-1121,"msg":"Invalid symbol."}` + strings.Repeat("x", 2000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(long))
	}))
	defer srv.Close()
	_, err := GetBodyOnce(context.Background(), srv.Client(), srv.URL, nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 400 || he.Error() != "http 400" {
		t.Fatalf("err=%v", err)
	}
	if len(he.Body) != 512 || !strings.HasPrefix(he.Body, `{"code":-1121`) {
		t.Fatalf("body len=%d prefix=%q", len(he.Body), he.Body[:40])
	}
}
