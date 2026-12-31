package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestSignalLogAppendOnlyAndDedup(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 9, 45, 0, 0, time.UTC)
	rec := SignalRecord{Kind: SignalPosition, Subject: "cn", EmittedAt: now, TradeDate: "2026-12-10", ParamsVersion: "v1",
		DedupKey: "position:cn:2026-12-10:v1", Payload: json.RawMessage(`{"weight":0.7}`)}
	id, inserted, err := s.AppendSignal(ctx, rec)
	if err != nil || !inserted || id <= 0 {
		t.Fatalf("first append: id=%d inserted=%v err=%v", id, inserted, err)
	}
	// 同一信号重复记录（打分反复重算）：不写入，保留第一次
	rec.Payload = json.RawMessage(`{"weight":0.3}`)
	if _, inserted, err := s.AppendSignal(ctx, rec); err != nil || inserted {
		t.Fatalf("duplicate append: inserted=%v err=%v", inserted, err)
	}
	got, err := s.RecentSignals(ctx, SignalPosition, "cn", 10)
	if err != nil || len(got) != 1 || string(got[0].Payload) != `{"weight":0.7}` || got[0].Source != SignalSourceLive {
		t.Fatalf("recent = %+v err=%v", got, err)
	}
	// 只追加：改与删都被触发器拒绝
	if _, err := s.db.ExecContext(ctx, `UPDATE signal_log SET payload='{}' WHERE id=?`, id); err == nil {
		t.Fatal("update should be rejected")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM signal_log WHERE id=?`, id); err == nil {
		t.Fatal("delete should be rejected")
	}
	// 非法输入
	if _, _, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalPosition}); err == nil {
		t.Fatal("missing fields should fail")
	}
	if _, _, err := s.AppendSignal(ctx, SignalRecord{Kind: "x", Subject: "y", TradeDate: "2026-12-10", DedupKey: "k", Payload: json.RawMessage(`{`)}); err == nil {
		t.Fatal("invalid payload should fail")
	}
}

func TestSignalLogSupersedeAndStats(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 9, 45, 0, 0, time.UTC)
	add := func(key, date string, supersedes int64) int64 {
		t.Helper()
		id, ok, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalAlert, Subject: "600519", EmittedAt: now, TradeDate: date, DedupKey: key, Supersedes: supersedes})
		if err != nil || !ok {
			t.Fatalf("append %s: %v", key, err)
		}
		return id
	}
	a := add("a", "2026-11-02", 0)
	b := add("b", "2026-11-03", 0)
	c := add("c", "2026-11-04", 0)
	fix := add("b-fix", "2026-11-03", b) // 修正 b：b 不再参与统计与评估

	pending, err := s.PendingSignals(ctx, 2, time.Time{}, 0, 0)
	if err != nil || len(pending) != 3 {
		t.Fatalf("pending = %+v err=%v", pending, err)
	}
	f := func(x float64) *float64 { return &x }
	yes, no := true, false
	if err := s.SaveSignalOutcomes(ctx, []SignalOutcome{
		{SignalID: a, Horizon: 5, EntryDate: "2026-11-02", ExitDate: "2026-11-09", Ret: 0.04, Excess: f(0.02), Hit: &yes, MaxDD: -0.01},
		{SignalID: c, Horizon: 5, EntryDate: "2026-11-04", ExitDate: "2026-11-11", Ret: -0.02, Excess: f(-0.01), Hit: &no, MaxDD: -0.03},
		{SignalID: fix, Horizon: 5, EntryDate: "2026-11-03", ExitDate: "2026-11-10", Ret: 0.01, MaxDD: -0.02},
		{SignalID: b, Horizon: 5, EntryDate: "2026-11-03", ExitDate: "2026-11-10", Ret: 0.5, MaxDD: -0.5}, // 被替代，不计入
		{SignalID: a, Horizon: 20, EntryDate: "2026-11-02", ExitDate: "2026-11-30", Ret: 0.1, MaxDD: -0.02},
	}, now); err != nil {
		t.Fatal(err)
	}
	// 重算覆盖，不重复
	if err := s.SaveSignalOutcomes(ctx, []SignalOutcome{{SignalID: a, Horizon: 5, EntryDate: "2026-11-02", ExitDate: "2026-11-09", Ret: 0.06, Excess: f(0.02), Hit: &yes, MaxDD: -0.01}}, now); err != nil {
		t.Fatal(err)
	}
	st, err := s.SignalStats(ctx, SignalAlert, "", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if st.Count != 3 || st.Since != "2026-11-02" || st.N != 3 || st.HitN != 2 || st.Hits != 1 || st.ExcessN != 2 {
		t.Fatalf("stats = %+v", st)
	}
	near := func(p *float64, want float64) bool { return p != nil && *p > want-1e-9 && *p < want+1e-9 }
	if !near(st.AvgRet, (0.06-0.02+0.01)/3) || !near(st.AvgExcess, 0.005) || !near(st.HitRate, 0.5) || !near(st.MaxDD, -0.02) {
		t.Fatalf("averages = ret %v excess %v hit %v dd %v", *st.AvgRet, *st.AvgExcess, *st.HitRate, *st.MaxDD)
	}
	pending, err = s.PendingSignals(ctx, 2, time.Time{}, 0, 0)
	if err != nil || len(pending) != 2 { // a 已有 5、20 两个期限
		t.Fatalf("pending after eval = %d err=%v", len(pending), err)
	}
	done, err := s.EvaluatedHorizons(ctx, []int64{a, c})
	if err != nil || !done[a][5] || !done[a][20] || !done[c][5] || done[c][20] {
		t.Fatalf("evaluated = %v err=%v", done, err)
	}
	empty, err := s.SignalStats(ctx, SignalNews, "", "", 5)
	if err != nil || empty.Count != 0 || empty.AvgRet != nil {
		t.Fatalf("empty stats = %+v err=%v", empty, err)
	}
}

func TestSignalEntryDays(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	now := time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC)
	var outcomes []SignalOutcome
	add := func(entry, version, source string, horizon int, replaces int64) int64 {
		t.Helper()
		i := len(outcomes)
		id, ok, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalUnusual, Subject: "600519", TradeDate: "2026-11-02",
			EmittedAt: now.Add(time.Duration(i) * time.Minute), DedupKey: strconv.Itoa(i), ParamsVersion: version, Source: source, Supersedes: replaces})
		if err != nil || !ok {
			t.Fatalf("append %d: %v", i, err)
		}
		outcomes = append(outcomes, SignalOutcome{SignalID: id, Horizon: horizon, EntryDate: entry,
			ExitDate: "2026-12-01", Excess: new(-0.004), Hit: new(i%2 == 0)})
		return id
	}
	for range 30 {
		add("2026-11-02", "v1", SignalSourceLive, 5, 0)
	}
	old := add("2026-11-04", "v1", SignalSourceLive, 5, 0)
	add("2026-11-03", "v1", SignalSourceLive, 5, old)
	add("2026-11-05", "v2", SignalSourceLive, 5, 0)
	add("2026-11-06", "v1", SignalSourceBacktest, 5, 0)
	add("2026-11-09", "v1", SignalSourceLive, 20, 0)
	if err := s.SaveSignalOutcomes(ctx, outcomes, now.AddDate(0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version          string
		horizon, n, days int
	}{{"v1", 5, 31, 2}, {"", 5, 32, 3}, {"v1", 20, 1, 1}, {"v1", 60, 0, 0}} {
		got, err := s.SignalStats(ctx, SignalUnusual, "600519", tc.version, tc.horizon)
		if err != nil || got.N != tc.n || got.EntryDays != tc.days || got.HitN != tc.n || got.ExcessN != tc.n {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
	}
}

func TestPendingSignalsPagingAndVersionStats(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	old := time.Date(2025, 1, 2, 2, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ { // 早于截止日、永远评估不了的旧记录
		if _, _, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalNews, Subject: "600001", EmittedAt: old, TradeDate: "2025-01-02", DedupKey: "old" + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int64
	for i, v := range []string{"v1", "v2", "v2"} {
		id, _, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalPosition, Subject: "CN", EmittedAt: now, TradeDate: "2026-12-0" + string(rune('1'+i)), ParamsVersion: v, DedupKey: "new" + string(rune('a'+i))})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	since := now.AddDate(0, 0, -400)
	page1, err := s.PendingSignals(ctx, 4, since, 0, 2)
	if err != nil || len(page1) != 2 || page1[0].ID != ids[0] {
		t.Fatalf("page1 = %+v err=%v", page1, err)
	}
	page2, err := s.PendingSignals(ctx, 4, since, page1[1].ID, 2)
	if err != nil || len(page2) != 1 || page2[0].ID != ids[2] {
		t.Fatalf("page2 = %+v err=%v", page2, err)
	}
	st, err := s.SignalStats(ctx, SignalPosition, "CN", "v2", 20)
	if err != nil || st.Count != 2 || st.Since != "2026-12-02" {
		t.Fatalf("v2 stats = %+v err=%v", st, err)
	}
	rec, ok, err := s.ActiveSignal(ctx, SignalPosition, "CN", "2026-12-02", "v2")
	if err != nil || !ok || rec.ID != ids[1] {
		t.Fatalf("active = %+v ok=%v err=%v", rec, ok, err)
	}
	fix, _, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalPosition, Subject: "CN", EmittedAt: now, TradeDate: "2026-12-02", ParamsVersion: "v2", DedupKey: "fix", Supersedes: ids[1]})
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok, _ := s.ActiveSignal(ctx, SignalPosition, "CN", "2026-12-02", "v2"); !ok || rec.ID != fix {
		t.Fatalf("active after fix = %+v", rec)
	}
	if _, ok, err := s.ActiveSignal(ctx, SignalPosition, "CN", "2026-12-09", "v2"); ok || err != nil {
		t.Fatalf("missing day: ok=%v err=%v", ok, err)
	}
}

func TestStrategyOutcomesRequeueOldMethod(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	id, _, err := s.AppendSignal(ctx, SignalRecord{Kind: SignalStrategy, Subject: "cs:1", EmittedAt: now.AddDate(-2, 0, 0), TradeDate: "2024-12-25", DedupKey: "old", Payload: json.RawMessage(`{"kind":"rotation","weight":1,"codes":["510300"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO signal_outcome(signal_id,horizon,entry_date,exit_date,ret,max_dd,evaluated_at) VALUES(?,20,'2024-12-26','2025-01-23',0.5,0,'old')`, id); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingSignals(ctx, 1, now.AddDate(-1, 0, 0), 0, 20)
	if err != nil || len(pending) != 1 || pending[0].ID != id {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	done, err := s.EvaluatedHorizons(ctx, []int64{id})
	if err != nil || done[id][20] {
		t.Fatalf("done=%v err=%v", done, err)
	}
	stats, err := s.SignalStats(ctx, SignalStrategy, "cs:1", "", 20)
	if err != nil || stats.Count != 1 || stats.N != 0 {
		t.Fatalf("old stats=%+v err=%v", stats, err)
	}
	if err := s.SaveSignalOutcomes(ctx, []SignalOutcome{{SignalID: id, Horizon: 20, Ret: .04, EqualEstimate: true}}, now); err != nil {
		t.Fatal(err)
	}
	stats, err = s.SignalStats(ctx, SignalStrategy, "cs:1", "", 20)
	if err != nil || stats.N != 1 || stats.Estimated != 1 || stats.AvgRet == nil || *stats.AvgRet != .04 {
		t.Fatalf("new stats=%+v err=%v", stats, err)
	}
	pending, err = s.PendingSignals(ctx, 1, now.AddDate(-1, 0, 0), 0, 20)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after recompute=%v err=%v", pending, err)
	}
}

func TestRecomputeTotalReturnOutcomes(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	var ids []int64
	for _, r := range []SignalRecord{{Kind: SignalScreener, Subject: "garp", DedupKey: "a"}, {Kind: SignalStrategy, Subject: "mf:1", DedupKey: "b", Payload: json.RawMessage(`{"kind":"multifactor"}`)}, {Kind: SignalStrategy, Subject: "cs:1", DedupKey: "c", Payload: json.RawMessage(`{"kind":"rotation"}`)}} {
		r.EmittedAt = now.AddDate(-2, 0, 0)
		r.TradeDate = "2024-01-01"
		id, _, err := s.AppendSignal(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO signal_outcome(signal_id,horizon,entry_date,exit_date,ret,max_dd,evaluated_at,equal_estimate) VALUES(?,20,'2024-01-02','2024-01-30',.7,0,'old',0)`, id); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := s.PendingSignals(ctx, 1, now.AddDate(-1, 0, 0), 0, 20)
	if err != nil || len(pending) != 2 || pending[0].ID != ids[0] || pending[1].ID != ids[1] {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	for _, phase := range []string{"old", "missing", "new"} {
		if phase != "old" {
			zero := 0.0
			var results []SignalOutcome
			for _, id := range ids[:2] {
				results = append(results, SignalOutcome{SignalID: id, Horizon: 20, EntryDate: "2024-01-02", ExitDate: "2024-01-30", Ret: .03, Excess: &zero, MissingTotalReturn: phase == "missing"})
			}
			if err := s.SaveSignalOutcomes(ctx, results, now); err != nil {
				t.Fatal(err)
			}
		}
		stats, err := s.ScreenerSignalStats(ctx, 20)
		st := stats["garp"]
		if err != nil || st.Count != 1 || (st.N == 1) != (phase == "new") || (st.MissingTotalReturn == 1) != (phase == "missing") || (st.Recomputing == 1) != (phase == "old") {
			t.Fatalf("%s %+v %v", phase, st, err)
		}
		mf, err := s.SignalStats(ctx, SignalStrategy, "mf:1", "", 20)
		if err != nil || st.EntryDays != st.N || mf.EntryDays != st.N || st.ExcessN != st.N || mf.ExcessN != st.N || (mf.AvgExcess != nil) != (phase == "new") {
			t.Fatalf("%s: screener=%+v strategy=%+v err=%v", phase, st, mf, err)
		}
		if phase != "new" && st.AvgRet != nil {
			t.Fatal("旧结果不能参与汇总")
		}
	}
}

func TestOutcomeRecoveryAndVersionGuard(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	now := time.Now()
	id, _, err := st.AppendSignal(ctx, SignalRecord{Kind: SignalStrategy, Subject: "mf:1", TradeDate: "2020-01-02", EmittedAt: now.AddDate(-5, 0, 0), DedupKey: "old", Payload: json.RawMessage(`{"kind":"multifactor","targets":[{"Code":"600000","Weight":1}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	items := []SignalOutcome{{SignalID: id, Horizon: 1, EntryDate: "2020-01-02", ExitDate: "2020-01-03"}, {SignalID: id, Horizon: 5, EntryDate: "2020-01-02", ExitDate: "2020-01-09"}}
	if err := st.SaveSignalOutcomes(ctx, items, now); err != nil {
		t.Fatal(err)
	}
	v := must(st.ScreenerBacktestVersion(ctx))(t)
	if _, err := st.db.Exec(`CREATE TRIGGER stop_version BEFORE INSERT ON meta WHEN NEW.key='screener.data_version'
		BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: "2020-01-03", Value: 105}}, now); err == nil {
		t.Fatal("没有模拟版本发布中断")
	}
	if _, err := st.db.Exec("DROP TRIGGER stop_version"); err != nil {
		t.Fatal(err)
	}
	path, _ := st.Paths()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = must(Open(path))(t)
	defer st.Close()
	if err := st.SaveSignalOutcomes(ctx, items, now, v); !errors.Is(err, ErrMarketChanging) {
		t.Fatal("不能写回更正前的旧结果", err)
	}
	done := must(st.EvaluatedHorizons(ctx, []int64{id}))(t)
	if done[id][1] || !done[id][5] {
		t.Fatalf("全收益只影响使用该点的前瞻期 %v", done)
	}
	// 老结果没有额外记录代码，按原目标识别。只订正 5 日区间中的乘数。
	if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{"600000": {{Date: "2020-01-06", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RepairBars(ctx, "600000", map[string]float64{"2020-01-06": 1.02}, nil); err != nil || len(must(st.EvaluatedHorizons(ctx, []int64{id}))(t)[id]) != 0 {
		t.Fatal("旧版持仓目标未作废", err)
	}
	if err := st.SaveSignalOutcomes(ctx, items, now); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "mt.db")
	if err := st.BackupMetaTo(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if err := ResetMarketProgress(ctx, backup); err != nil {
		t.Fatal(err)
	}
	rebuilt := must(Open(backup))(t)
	defer rebuilt.Close()
	if len(must(rebuilt.EvaluatedHorizons(ctx, []int64{id}))(t)[id]) != 0 || len(must(rebuilt.PendingSignals(ctx, 2, now, 0, 10))(t)) != 1 {
		t.Error("重建行情应保留原信号，派生收益全部待重算")
	}
}

func TestLargeOutcomeRecovery(t *testing.T) {
	st, ctx := openTemp(t), t.Context()
	// 半数为没有预存代码的旧战绩，另一半使用新格式。前 1000 只在区间内更正。
	if _, err := st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(0) UNION ALL SELECT n+1 FROM seq WHERE n<49999)
		INSERT INTO signal_log(kind,subject,emitted_at,trade_date,dedup_key)
		SELECT 'alert', printf('%06d',600000+n%2000),'2020-01-02','2020-01-02',n FROM seq;
		INSERT INTO signal_outcome(signal_id,horizon,entry_date,exit_date,ret,max_dd,evaluated_at,market_codes)
		SELECT id,5,'2020-01-02','2020-01-09',0,0,'old',CASE WHEN id%2=0 THEN json_array(subject) END FROM signal_log`); err != nil {
		t.Fatal(err)
	}
	changes := outcomeChanges{}
	for i, code := range marketCodes(2000) {
		day := "2020-01-06"
		if i >= 1000 {
			day = "2020-01-10"
		}
		changes[code] = []string{day}
	}
	raw, _ := json.Marshal(changes)
	if err := st.SetSetting(ctx, pendingScreenerWrite+st.pendingPrefix+"large", "20200106|"+string(raw)); err != nil {
		t.Fatal(err)
	}
	path, _ := st.Paths()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	st = must(Open(path))(t)
	defer st.Close()
	t.Log("重开", time.Since(start))
	var n int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM signal_outcome WHERE market_codes=''").Scan(&n); err != nil || n != 25000 {
		t.Fatalf("待重算 %d %v", n, err)
	}
	if _, err := st.ScreenerBacktestVersion(ctx); err != nil {
		t.Fatal(err)
	}
}
