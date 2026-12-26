package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

func TestRebuildMarketFromPersonalCopy(t *testing.T) {
	ctx := t.Context()
	t.Setenv("MT_TICK_DB", "")
	old := filepath.Join(t.TempDir(), "mt.db")
	st, err := store.Open(old)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, time.Now()))
	must(st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600000": {{Date: "2026-12-25", Close: 10, Mult: 1}}}))
	_, _, err = st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: "big-value", TradeDate: "2026-12-25", EmittedAt: time.Now(), DedupKey: "keep-signal"})
	must(err)
	must(st.SetSettings(ctx, map[string]string{"init.state": "done", "track.backtest.screener.big-value": "old", "schedule.full_stocks.done": "2026-12-25", "schedule.full_stocks_mode": "manual", "personal": "keep"}))
	must(st.Close())
	// 不能在有行情的目录上执行，也不能替用户新建元库。
	cmd := func(path string) error { return cmdRebuildMarket([]string{"-db", path, "-yes"}) }
	if err := cmd(old); err == nil {
		t.Fatal("不应改动仍有行情库的目录")
	}
	target := filepath.Join(t.TempDir(), "mt.db")
	if err := cmd(target); err == nil {
		t.Fatal("不存在的个人库不能创建")
	}
	raw, err := os.ReadFile(old)
	must(err)
	must(os.WriteFile(target, raw, 0600))
	if err := cmdRebuildMarket([]string{"-db", target}); err == nil {
		t.Fatal("缺少 -yes 不应改动进度")
	}
	db, err := sql.Open("sqlite", target)
	must(err)
	_, err = db.Exec(`INSERT INTO preset_screen_step(d,filter,version,codes) VALUES('2026-01-05','p','1','600000');
		INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES('s','1','2026-12-25','{}','{}','now');
		INSERT INTO param_set(version,name,params_json,created_at) VALUES('keep-me','我的参数','{}','now');
		CREATE TRIGGER interrupt BEFORE DELETE ON strategy_stat BEGIN SELECT RAISE(ABORT,'stop'); END;`)
	must(err)
	must(db.Close())
	if err := cmd(target); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("需要传播写入错误 %v", err)
	}
	db, err = sql.Open("sqlite", target)
	must(err)
	var n int
	must(db.QueryRow("SELECT COUNT(*) FROM stock_list WHERE last_date IS NOT NULL").Scan(&n))
	if n != 1 {
		t.Fatal("出错时必须整体回滚")
	}
	_, err = db.Exec("DROP TRIGGER interrupt")
	must(err)
	// 从 v1.0.0 的个人库直接恢复时还没有日线历史起点，重建不能依赖新版启动迁移。
	_, err = db.Exec("ALTER TABLE stock_list DROP COLUMN hist_from; UPDATE meta SET value='1' WHERE key='schema_version'")
	must(err)
	must(db.Close())
	must(cmd(target))
	must(cmd(target))
	db, err = sql.Open("sqlite", target)
	must(err)
	must(db.QueryRow("SELECT value FROM meta WHERE key='schema_version'").Scan(&n))
	if n != 1 {
		t.Fatalf("重建不应提前升级数据结构：%d", n)
	}
	must(db.Close())
	for _, p := range []string{store.DefaultDuckPath(target), store.DefaultTickDuckPath(target)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("重置命令不应创建分析库：%v", err)
		}
	}
	st, err = store.Open(target)
	must(err)
	defer st.Close()
	stats, err := st.StockStats(ctx)
	must(err)
	if stats.WithBars != 0 || stats.Last != "" {
		t.Fatalf("空行情库还有进度：%+v", stats)
	}
	for k, want := range map[string]string{"init.state": "", "track.backtest.screener.big-value": "", "schedule.full_stocks.done": "", "schedule.full_stocks_mode": "manual", "personal": "keep"} {
		if got, err := st.Setting(ctx, k); err != nil || got != want {
			t.Errorf("%s = %q %v，想要 %q", k, got, err, want)
		}
	}
	db, err = sql.Open("sqlite", target)
	must(err)
	defer db.Close()
	for table, want := range map[string]int{"strategy_stat": 0, "preset_screen_step": 0, "param_set": 1, "signal_log": 1} {
		must(db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n))
		if n != want {
			t.Errorf("%s 还剩 %d 行，应为 %d", table, n, want)
		}
	}
}

func TestRebuildMarketRejectsUnfinishedConversion(t *testing.T) {
	t.Setenv("MT_TICK_DB", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "mt.db")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.DefaultDuckPath(path)+".sqlite-fallback.bak", []byte("backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cmdRebuildMarket([]string{"-db", path, "-yes"}); err == nil || !strings.Contains(err.Error(), "空目录") {
		t.Fatalf("中断的转换不能当作个人数据恢复：%v", err)
	}
}
