package web

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func openFundFixture(t *testing.T, st *store.Store) backtest.CustomSpec {
	t.Helper()
	if err := st.SaveStockBars(t.Context(), "mock", map[string][]ds.StockBar{"510300": {
		{Date: "2026-11-26", Close: 4, Mult: 1}, {Date: "2026-11-27", Close: 4.1, Mult: 1}, {Date: "2026-11-30", Close: 4.2, Mult: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, From: "2026-11-26",
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1}}, StopLossPct: 10}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestCustomPreviewSeparatesOpenPosition(t *testing.T) {
	srv, st := newToolServer(t)
	out, err := (aiToolBackend{s: srv}).CustomBacktestPreview(t.Context(), openFundFixture(t, st))
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	open, _ := m["openPosition"].(*backtest.CustomTrade)
	if m["totalTrades"] != 0 || len(m["recentTrades"].([]backtest.CustomTrade)) != 0 || open == nil || !open.Open {
		t.Errorf("试算应单列持仓: %+v", m)
	}
}

func TestAutoBindingRechecksAtStartup(t *testing.T) {
	srv, st := newToolServer(t)
	ctx, now := t.Context(), time.Now()
	spec := openFundFixture(t, st)
	id, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "自动跟踪", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("cs:%d", id)
	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "跟踪", Cash: 1e5, Start: "2026-11-01"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ReplaceSimBindings(ctx, account, []store.SimBinding{{StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}}, now); err != nil {
		t.Fatal(err)
	}
	// 模拟升级前已通过的体检，保留原始参数版本。
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,'2026-11-30','{"available":true}','{"status":"pass"}','2026-11-30')`, key, store.CustomSpecVersion(spec))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	def, err := job.ResolveStrategy(ctx, st, key, now)
	if err != nil || job.AutoSimBlock(def) != "规则更新，正在重算" {
		t.Errorf("原体检应失效并提示重算: %q err=%v", job.AutoSimBlock(def), err)
	}
	// 冻结一个独立的队列，检查策略库展开时的顺序和提示，不能由它触发下面的启动重算。
	q := srv.strategyStatQueue()
	q.running = true
	all, _, err := srv.loadStrategies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.attachStrategyStats(ctx, all, true); err != nil {
		t.Fatal(err)
	}
	if len(q.pending) == 0 || q.pending[0].key != key {
		t.Error("自动跟踪策略应优先计算")
	}
	for _, r := range all {
		if r.env.Key == key && (!r.env.Pending || r.env.PendingNote != "规则更新，正在重算" || r.env.Backtest != nil || len(r.env.Check) > 0) {
			t.Errorf("旧结果应隐藏并显示重算提示: %+v", r.env)
		}
	}
	s := New(Options{Static: fstest.MapFS{}}, st, srv.hub, srv.runner)
	defer srv.runner.Shutdown(context.Background())
	defer s.Close()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		def, err = job.ResolveStrategy(ctx, st, key, now)
		if err != nil {
			t.Fatal(err)
		}
		if def.Check == job.CheckFail && job.AutoSimBlock(def) != "" {
			return
		}
	}
	t.Fatalf("未打开策略页时应自动重算并拦截样本不足的策略，实际体检 %q", def.Check)
}

func TestAutoStatRetryBeforeTradingClose(t *testing.T) {
	srv, _ := newToolServer(t)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, ds.Shanghai)
	first := srv.autoStatRetryDelay(t.Context(), now, 0)
	second := srv.autoStatRetryDelay(t.Context(), now, 1)
	if first <= 0 || second <= first {
		t.Fatalf("需要限次退避: %v %v", first, second)
	}
	for _, tc := range []struct {
		start time.Time
		want  string
	}{
		{now, "2026-12-25 14:30"},
		{now.Add(6 * time.Hour), "2026-12-28 14:30"},
	} {
		got := tc.start.Add(srv.autoStatRetryDelay(t.Context(), tc.start, 2))
		if got.Format("2006-01-02 15:04") != tc.want {
			t.Errorf("%v 补试时间 %v", tc.start, got)
		}
	}
}
