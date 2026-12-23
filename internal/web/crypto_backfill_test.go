package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// backfillBlockSource 是阻塞到 ctx 结束的现货桩源，供 409/取消测试。
type backfillBlockSource struct{}

func (backfillBlockSource) Name() string { return "okx" }
func (backfillBlockSource) Klines(ctx context.Context, _, _ string, _, _ int64) ([]ds.Kline, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (backfillBlockSource) Price(context.Context, string) (float64, error) { return 0, nil }

// X3：回填 REST——鉴权/CSRF、400 校验、409 忙、DELETE 取消与状态。
func TestCryptoBackfillREST(t *testing.T) {
	// 清理顺序（t.Cleanup 后进先出）：取消生命周期 → 等回填 goroutine 退出 → 关闭存储 → 最后才删 TempDir；
	// 否则 Windows 下 backfill-web-market.duckdb 仍被占用，TempDir RemoveAll 报 unlinkat 失败。
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "backfill-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	life, stop := context.WithCancel(context.Background())
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{backfillBlockSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	syncer.AttachLifecycle(life)
	t.Cleanup(func() {
		stop()
		syncer.WaitBackfill()
		if err := st.Close(); err != nil {
			t.Errorf("关闭存储：%v", err)
		}
	})
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()

	if w := do(h, "POST", "/api/crypto/backfill", `{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1h","days":1}`, nil, "http://mt.local"); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 status=%d", w.Code)
	}
	cookies := testAdminCookies(t, h)
	if w := do(h, "POST", "/api/crypto/backfill", `{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1h","days":1}`, cookies, "http://evil.local"); w.Code != http.StatusForbidden {
		t.Fatalf("CSRF status=%d", w.Code)
	}
	for _, body := range []string{
		`{"venue":"bybit","market":"spot","symbol":"BTCUSDT","interval":"1h","days":1}`,
		`{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1h","days":366}`,
		`{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1m","days":8}`,
		`{"venue":"okx","market":"perp","symbol":"BTCUSDT","interval":"1h","days":1}`,
		`{"venue":"okx","market":"spot","symbol":"ETHUSDT","interval":"1h","days":1}`,
	} {
		if w := do(h, "POST", "/api/crypto/backfill", body, cookies, "http://mt.local"); w.Code != http.StatusBadRequest {
			t.Fatalf("非法请求 %s status=%d", body, w.Code)
		}
	}
	// 空闲时取消 → 409。
	if w := do(h, "DELETE", "/api/crypto/backfill", "", cookies, "http://mt.local"); w.Code != http.StatusConflict {
		t.Fatalf("空闲取消 status=%d", w.Code)
	}
	var state job.BackfillStatus
	if w := do(h, "GET", "/api/crypto/backfill", "", cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("状态 status=%d", w.Code)
	} else if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.State != "idle" {
		t.Fatalf("空闲状态=%+v err=%v", state, err)
	}
	// 启动（桩源阻塞，任务保持 running）。
	if w := do(h, "POST", "/api/crypto/backfill", `{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1h","days":1}`, cookies, "http://mt.local"); w.Code != http.StatusAccepted {
		t.Fatalf("启动 status=%d body=%s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/api/crypto/backfill", `{"venue":"okx","market":"spot","symbol":"BTCUSDT","interval":"1h","days":1}`, cookies, "http://mt.local"); w.Code != http.StatusConflict {
		t.Fatalf("忙时 status=%d", w.Code)
	}
	if w := do(h, "GET", "/api/crypto/backfill", "", cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("状态 status=%d", w.Code)
	} else if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.State != "running" {
		t.Fatalf("运行状态=%+v err=%v", state, err)
	}
	// 取消后 1 秒内进入 cancelled。
	if w := do(h, "DELETE", "/api/crypto/backfill", "", cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("取消 status=%d", w.Code)
	}
	deadline := time.Now().Add(time.Second)
	for {
		w := do(h, "GET", "/api/crypto/backfill", "", cookies, "http://mt.local")
		if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if state.State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("取消后 1 秒内未停止：%+v", state)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w := do(h, "DELETE", "/api/crypto/backfill", "", cookies, "http://mt.local"); w.Code != http.StatusConflict {
		t.Fatalf("取消后再次取消 status=%d", w.Code)
	}
}
