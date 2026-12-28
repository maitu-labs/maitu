package web

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
)

type webQueuedUS struct {
	webFakeUS
	calls *int
	limit time.Duration
}

func (f webQueuedUS) IntradayBars(ctx context.Context, market, symbol, period string, from, to int64) ([]ds.IntradayBar, error) {
	*f.calls++
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > f.limit {
		return nil, errors.New("分时总等待应限在 5.5 秒内")
	}
	if *f.calls == 1 {
		return nil, errors.New("美股分钟线：短时间内请求太多，正在等 Yahoo 的额度，几秒后再试")
	}
	return f.webFakeUS.IntradayBars(ctx, market, symbol, period, from, to)
}

func TestUSIntradayWaitingForQuota(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	now := time.Date(2026, 12, 28, 15, 0, 0, 0, time.UTC)
	srv.now = func() time.Time { return now }
	calls := 0
	f := webQueuedUS{calls: &calls, limit: 5500 * time.Millisecond}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	const path = "/api/securities/us/CAL/intraday?period=1m"
	w := do(h, http.MethodGet, path, "", cookies, "")
	if w.Code != http.StatusAccepted || w.Header().Get("Retry-After") != "3" || usDecode(t, w.Body.String())["retryAfterSec"] != float64(3) {
		t.Fatalf("应提示三秒后重试：%d %s", w.Code, w.Body)
	}
	now = now.Add(3 * time.Second)
	for range 2 {
		w = do(h, http.MethodGet, path, "", cookies, "")
		if w.Code != http.StatusOK || calls != 2 {
			t.Fatalf("排队结果不能缓存，成功后应复用：%d %d %s", w.Code, calls, w.Body)
		}
	}
}

// webSettlingUS 模拟收盘后几分钟内的 Yahoo：收盘 5 分钟后才给出最后一分钟。
type webSettlingUS struct {
	webFakeUS
	now   *time.Time
	calls *int
}

func (f webSettlingUS) IntradayBars(_ context.Context, _, _, _ string, _, toMs int64) ([]ds.IntradayBar, error) {
	*f.calls++
	bars := []ds.IntradayBar{{T: toMs - 120_000, Open: 1, High: 1, Low: 1, Close: 345.57, Volume: 1}}
	if f.now.UnixMilli() >= toMs+5*60_000 {
		bars = append(bars, ds.IntradayBar{T: toMs - 60_000, Open: 1, High: 1, Low: 1, Close: 345.67, Volume: 1})
	}
	return bars, nil
}

// 2026-12-25 02:06 苹果分时停在 01:58：收盘那一刻取到的还差最后一分钟，却按休市缓存了 10 分钟。
// 收盘前后取到的只短暂复用；15 分钟后、已经补齐的才放 10 分钟。
func TestUSIntradayRefetchesLastMinuteAfterClose(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	closeAt := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC) // 平安夜 13:00 提前收盘
	now, calls := closeAt.Add(-5*time.Second), 0
	srv.now = func() time.Time { return now }
	f := webSettlingUS{now: &now, calls: &calls}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	get := func(offset time.Duration) (last float64, settling any) {
		t.Helper()
		now = closeAt.Add(offset)
		w := do(h, http.MethodGet, "/api/securities/us/AAPL/intraday?period=1m", "", cookies, "")
		if w.Code != http.StatusOK {
			t.Fatalf("收盘后 %v：%d %s", offset, w.Code, w.Body)
		}
		body := usDecode(t, w.Body.String())
		bars := body["bars"].([]any)
		return bars[len(bars)-1].(map[string]any)["c"].(float64), body["settling"]
	}
	if last, settling := get(-5 * time.Second); last != 345.57 || settling != false {
		t.Fatalf("收盘前：%v %v", last, settling)
	}
	if last, settling := get(40 * time.Second); last != 345.57 || settling != true {
		t.Fatalf("刚收盘：%v %v", last, settling)
	}
	if last, _ := get(6 * time.Minute); last != 345.67 {
		t.Fatalf("收盘 6 分钟后还是缺最后一分钟：%v", last)
	}
	if last, settling := get(16 * time.Minute); last != 345.67 || settling != false {
		t.Fatalf("收盘 16 分钟后：%v %v", last, settling)
	}
	before := calls
	if get(25 * time.Minute); calls != before {
		t.Fatalf("已经补齐的应复用 10 分钟，又取了 %d 次", calls-before)
	}
}

func TestUSIntradayRetryRejectsUpstream(t *testing.T) {
	for _, err := range []error{ext.ErrRateLimited, errors.New("上游限流，45 秒后再试"), errors.Join(ext.ErrRateLimited, errors.New("正在等 Yahoo 的额度"))} {
		if n := usIntradayRetry(err); n != 0 {
			t.Errorf("%v 不得转成快速重试：%d", err, n)
		}
	}
}
