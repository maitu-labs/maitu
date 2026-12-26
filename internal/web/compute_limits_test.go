package web

import (
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func setLimit(t *testing.T, limit *time.Duration, d time.Duration) {
	t.Helper()
	prev := *limit
	*limit = d
	t.Cleanup(func() { *limit = prev })
}

const mfBacktestBody = `{"from":"2024-01-01","weights":{"value":1},"rebalance":"monthly","topN":10,"weighting":"equal"}`

// 排队到点：回测和策略对比都说明是排队太久、前面在算什么，不叫人改条件；卡片摘要不把“没轮到”写成当天的结果。
func TestMultiFactorQueueTimeoutMessages(t *testing.T) {
	t.Cleanup(job.ForceComputeGate())
	srv, h, st := newTestServerWithStore(t)
	ck := testAdminCookies(t, h)
	occupyFactorGate(t)
	setLimit(t, &multiFactorQueueLimit, 20*time.Millisecond)
	setLimit(t, &multiFactorStatTimeout, 20*time.Millisecond)
	check := func(name, body string) {
		t.Helper()
		if !strings.Contains(body, "前面还有一份因子研究在算") || !strings.Contains(body, "不用改条件") || strings.Contains(body, "缩短区间") {
			t.Fatalf("%s：%s", name, body)
		}
	}
	w := do(h, http.MethodPost, "/api/multifactor/backtest", mfBacktestBody, ck, "http://mt.local")
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("回测：%d %s", w.Code, w.Body)
	}
	check("回测", w.Body.String())

	saved, err := st.SaveMultiFactorStrategy(t.Context(), store.MultiFactorStrategy{Name: "排队", Spec: backtest.MultiFactorSpec{From: "2024-01-01", Weights: map[string]float64{"value": 1}}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	w = do(h, http.MethodPost, "/api/strategies/compare", `{"keys":["`+key+`"]}`, ck, "http://mt.local")
	if w.Code != http.StatusOK {
		t.Fatalf("对比：%d %s", w.Code, w.Body)
	}
	check("对比", w.Body.String())

	it, _, _, err := srv.findStrategy(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	date, err := st.StrategyDataDate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	srv.computeStrategyStat(t.Context(), strategyStatJob{key: key, specVersion: it.env.SpecVersion, dataDate: date, kind: it.env.Kind})
	if stats, err := st.StrategyStats(t.Context(), []string{key}); err != nil || len(stats[key]) != 0 {
		t.Fatalf("没轮到不应写结果：%+v %v", stats, err)
	}
}

// 计算到点：照旧提示缩短区间。
func TestMultiFactorRunTimeoutMessage(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	ck := testAdminCookies(t, h)
	setLimit(t, &multiFactorRunLimit, time.Nanosecond)
	if w := do(h, http.MethodPost, "/api/multifactor/backtest", mfBacktestBody, ck, "http://mt.local"); w.Code != http.StatusGatewayTimeout || !strings.Contains(w.Body.String(), "缩短区间") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// 选股回测没算成（含排队太久）的，点重试要重新排，不能一直拿上次的失败。
func TestScreenerBacktestFailedJobRestarts(t *testing.T) {
	q := &screenerBacktestQueue{jobs: map[string]*screenerBacktestJob{}}
	now := time.Now()
	submit := func() (screenerBacktestJob, bool) {
		t.Helper()
		j, start, err := q.submit("a", backtest.MultiFactorSpec{}, "", "", now, false)
		if err != nil {
			t.Fatal(err)
		}
		return j, start
	}
	submit()
	q.finish(q.next(now), nil, "排队太久", now, true)
	if j, _ := q.get("a", now); j.State != "failed" || j.Error != "排队太久" {
		t.Fatalf("失败原因要留给页面看：%+v", j)
	}
	if j, start := submit(); j.State != "queued" || !start {
		t.Fatalf("重试应重新排：%+v", j)
	}
	q.finish(q.next(now), &screenerBacktestSummary{}, "", now, true)
	if len(q.kept) != 1 {
		t.Fatalf("同一任务不应记两次：%v", q.kept)
	}
}

// 前端时限要大于后端“排队＋计算”，两处写的上限要一致。
func TestQueuedTimeoutsMatchFrontend(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/api/timeouts.ts")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]time.Duration{"COMPUTE_QUEUE_LIMIT_MS": multiFactorQueueLimit, "COMPUTE_RUN_LIMIT_MS": multiFactorRunLimit} {
		m := regexp.MustCompile(name + `: number = ([0-9_]+)`).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("timeouts.ts 里没有 %s", name)
		}
		if ms, _ := strconv.Atoi(strings.ReplaceAll(string(m[1]), "_", "")); time.Duration(ms)*time.Millisecond != want {
			t.Errorf("%s = %d 毫秒，后端是 %v", name, ms, want)
		}
	}
}
