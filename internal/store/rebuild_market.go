package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ResetMarketProgress 仅供 mt rebuild-market 显式调用。只有个人库副本的目录没有日线、估值和盘口，
// 不能照旧按 stock_list.last_date 跳过取数。保留用户设置、策略、持仓和发出过的信号。
func ResetMarketProgress(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if filepath.Ext(path) != ".db" || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("请指定非空的个人库副本（例如 mt.db）")
	}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return errors.New("重建前请把个人库副本单独放进空目录，不能在原数据目录执行")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=rw")
	if err != nil {
		return err
	}
	defer db.Close()
	state, err := readSchemaState(ctx, db)
	if err != nil {
		return err
	}
	if err := state.check(SchemaVersion); err != nil {
		return err
	}
	if state.upgradingTo != 0 {
		return errors.New("这是升级中断的库，请改用升级前的个人库副本")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// v1.0.0 还没有 hist_from。直接在副本上重置，不改原版本号，首次启动照常升级。
	var hasHistory bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('stock_list') WHERE name='hist_from')").Scan(&hasHistory); err != nil {
		return err
	}
	reset := "UPDATE stock_list SET last_date=NULL,source=NULL"
	if hasHistory {
		reset += ",hist_from=NULL"
	}
	for _, stmt := range []string{
		reset,
		"DELETE FROM strategy_stat",
		// 个人库副本不含任何原行情，首次开库完成迁移后再作废派生收益，保留原信号。
		`INSERT OR REPLACE INTO meta(key,value) VALUES('screener.pending.rebuild','0|rebuild')`,
		"DELETE FROM preset_screen_step",
		"DELETE FROM score_daily",
		"DELETE FROM signal_event",
		"DELETE FROM pm_series_sync",
		`DELETE FROM meta WHERE key IN (
			'init.state','stocks.list_at','stocks.list_reused_at','valuation.fin_files_complete_at',
			'sync.hs300tr.retry','ohlc_backfill_result','schedule.weekly_fundamentals.done',
			'schedule.fast.success','schedule.full_stocks.success','schedule.full_stocks.done',
			'schedule.full_stocks.date','schedule.full_stocks.due','schedule.full_stocks.retry',
			'schedule.daily_maintenance.done','schedule.fast.partial','schedule.daily_retry.due','schedule.core_retry.due',
			'schedule.global_indices.last_try','screener.snapshot_version','screener.snapshot_rows')
			OR key GLOB 'track.backtest.*' OR key GLOB 'schedule.first_backfill.*.done'`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("重置行情进度失败，未保存更改：%w", err)
		}
	}
	return tx.Commit()
}
