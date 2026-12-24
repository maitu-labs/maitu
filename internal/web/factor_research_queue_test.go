package web

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

func shortenFactorResearchTimes(t *testing.T, wait, lease time.Duration) {
	t.Helper()
	w, l := factorResearchWait, factorResearchLease
	factorResearchWait, factorResearchLease = wait, lease
	t.Cleanup(func() { factorResearchWait, factorResearchLease = w, l })
}

// occupyFactorGate 占住因子研究的名额，返回放手函数。
func occupyFactorGate(t *testing.T) func() {
	t.Helper()
	in, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = job.NewFactorResearchTask(false).Run(context.Background(), func(context.Context) error {
			close(in)
			<-stop
			return nil
		})
	}()
	<-in
	released := false
	release := func() {
		if !released {
			released = true
			close(stop)
			<-done
		}
	}
	t.Cleanup(release)
	return release
}

// 一次都没算过、前面还有别的在算：不一直挂着，先告诉页面在排队、等的是什么；轮到以后再问就是结果。同一区间只排一份。
func TestFactorResearchPendingWhileQueued(t *testing.T) {
	shortenFactorResearchTimes(t, 20*time.Millisecond, time.Minute)
	srv, h, st := newTestServerWithStore(t)
	ck := testAdminCookies(t, h)
	if err := st.SaveStockBars(context.Background(), "test", map[string][]ds.StockBar{"600000": {{Date: "2026-12-17", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	get := func(query string) (v factorResearchResponse) {
		t.Helper()
		w := do(h, http.MethodGet, "/api/screener/factor-research"+query, "", ck, "http://mt.local")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("factor research: %d %s", w.Code, w.Body)
		}
		return v
	}
	release := occupyFactorGate(t)
	for _, q := range []string{"", "?from=2015-01-01", "", "?from=2020-01-01&to=2026-12-17"} {
		if v := get(q); !v.Pending || !v.Updating || v.QueuedBehind != "因子研究" {
			t.Fatalf("%q 应说明在排队：%+v", q, v)
		}
	}
	f := srv.factorResearchFlights()
	f.mu.Lock()
	n := len(f.running)
	f.mu.Unlock()
	if n != 2 {
		t.Fatalf("不填起点和填默认起点应共用一份，得到 %d 份", n)
	}
	release()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if v := get(""); !v.Pending {
			if v.AsOf != "2026-12-17" || v.QueuedBehind != "" {
				t.Fatalf("轮到以后应给出结果：%+v", v)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatal("名额让出后一直没有结果")
		}
	}
}

// 排队的那份没人再来问：撤掉，不占位置，也不算出错。
func TestFactorResearchDropsAbandonedQueue(t *testing.T) {
	shortenFactorResearchTimes(t, 10*time.Millisecond, 60*time.Millisecond)
	srv, _, _ := newTestServerWithStore(t)
	occupyFactorGate(t)
	fl := srv.startFactorResearch("2020-01-01", "", true)
	if fl == nil {
		t.Fatal("没有启动")
	}
	select {
	case <-fl.done:
	case <-time.After(5 * time.Second):
		t.Fatal("没人等的排队没有撤掉")
	}
	if text := srv.recentFactorResearchError("2020-01-01", ""); text != "" {
		t.Fatalf("撤掉不应算出错：%q", text)
	}
}

// 刚刚没算出来：先把原因报给页面一次，不自动重算；再来问（用户点重试）才重新算。过了保留时间的旧错误不再提。
func TestFactorResearchReportsRecentFailureOnce(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	f := srv.factorResearchFlights()
	f.errs[factorResearchKey("", "")] = factorResearchFailure{"没有算出来", time.Now()}
	f.errs[factorResearchKey("2020-01-01", "")] = factorResearchFailure{"很久以前的错误", time.Now().Add(-2 * factorResearchErrorHold)}
	if got := srv.recentFactorResearchError("", ""); got != "没有算出来" {
		t.Fatalf("应报出原因，得到 %q", got)
	}
	if got := srv.recentFactorResearchError("", ""); got != "" {
		t.Fatalf("只报一次，得到 %q", got)
	}
	if got := srv.recentFactorResearchError("2020-01-01", ""); got != "" {
		t.Fatalf("旧错误不应再提，得到 %q", got)
	}
}
