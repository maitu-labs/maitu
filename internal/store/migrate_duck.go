package store

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultDuckPath 由主库路径推导 DuckDB 投研分析主库路径（如 data/mt.db → data/market.duckdb）。
func DefaultDuckPath(mainPath string) string {
	if mainPath == "" || mainPath == ":memory:" || strings.HasPrefix(mainPath, "file::memory:") {
		return ":memory:"
	}
	dir := filepath.Dir(mainPath)
	base := strings.TrimSuffix(filepath.Base(mainPath), filepath.Ext(mainPath))
	if base == "mt" {
		return filepath.Join(dir, "market.duckdb")
	}
	return filepath.Join(dir, base+"-market.duckdb")
}

// DefaultTickDuckPath 由主库路径推导独立 DuckDB 高频盘口库路径（如 data/mt.db → data/tick.duckdb）。
func DefaultTickDuckPath(mainPath string) string {
	if mainPath == "" || mainPath == ":memory:" || strings.HasPrefix(mainPath, "file::memory:") {
		return ":memory:"
	}
	dir := filepath.Dir(mainPath)
	base := strings.TrimSuffix(filepath.Base(mainPath), filepath.Ext(mainPath))
	if base == "mt" {
		return filepath.Join(dir, "tick.duckdb")
	}
	return filepath.Join(dir, base+"-tick.duckdb")
}

const duckSchema = `
CREATE TABLE IF NOT EXISTS analytical_migration (name VARCHAR PRIMARY KEY);

-- 行情库自身的小统计（目前只有普通版用：日线的最早、最晚日期，见 bar_days.go）。
CREATE TABLE IF NOT EXISTS market_meta (
  key   TEXT PRIMARY KEY,
  value BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS raw_metric (
  metric     TEXT NOT NULL,
  trade_date TEXT NOT NULL,
  source     TEXT NOT NULL,
  value      DOUBLE NOT NULL,
  fetched_at TEXT NOT NULL,
  PRIMARY KEY (metric, trade_date, source)
);

CREATE TABLE IF NOT EXISTS stock_bar (
  code   TEXT NOT NULL,
  d      INTEGER NOT NULL,
  close  DOUBLE NOT NULL,
  mult   DOUBLE NOT NULL,
  source TEXT NOT NULL,
  PRIMARY KEY (code, d)
);

CREATE TABLE IF NOT EXISTS index_bar (
  code       VARCHAR NOT NULL,
  date       VARCHAR NOT NULL,
  close      DOUBLE NOT NULL,
  open       DOUBLE,
  high       DOUBLE,
  low        DOUBLE,
  source     VARCHAR NOT NULL,
  updated_at VARCHAR NOT NULL,
  PRIMARY KEY (code, date)
);

CREATE TABLE IF NOT EXISTS stock_daily_ext (
  code     TEXT NOT NULL,
  d        INTEGER NOT NULL,
  open     DOUBLE,
  high     DOUBLE,
  low      DOUBLE,
  volume   DOUBLE,
  amount   DOUBLE,
  pe_ttm   DOUBLE,
  pb       DOUBLE,
  total_mv DOUBLE,
  float_mv DOUBLE,
  PRIMARY KEY (code, d)
);

CREATE TABLE IF NOT EXISTS stock_fundamental (
  code TEXT NOT NULL, report_date TEXT NOT NULL, published_at TEXT NOT NULL,
  roe DOUBLE, net_profit_yoy DOUBLE, rev_yoy DOUBLE, div_yield_ttm DOUBLE, debt_ratio DOUBLE, updated_at TEXT NOT NULL,
  PRIMARY KEY (code, report_date)
);

CREATE TABLE IF NOT EXISTS stock_cash_dividend (
  code TEXT NOT NULL, ex_date TEXT NOT NULL, report_date TEXT NOT NULL, cash_per_share DOUBLE NOT NULL,
  PRIMARY KEY (code, ex_date, report_date)
);

CREATE TABLE IF NOT EXISTS stock_share (
  code         TEXT NOT NULL,
  d            INTEGER NOT NULL,
  kind         INTEGER NOT NULL,
  total_shares DOUBLE,
  float_shares DOUBLE,
  bonus        DOUBLE,
  PRIMARY KEY (code, d, kind)
);

CREATE TABLE IF NOT EXISTS stock_fin_report (
  code          TEXT NOT NULL,
  period        INTEGER NOT NULL,
  published     TEXT NOT NULL,
  np_parent     DOUBLE,
  equity_parent DOUBLE,
  total_shares  DOUBLE,
  PRIMARY KEY (code, period)
);

CREATE TABLE IF NOT EXISTS stock_fin_revision (
  code TEXT NOT NULL, period INTEGER NOT NULL, known_on INTEGER NOT NULL,
  np_parent DOUBLE, equity_parent DOUBLE, total_shares DOUBLE,
  PRIMARY KEY (code, period, known_on)
);

CREATE TABLE IF NOT EXISTS valuation_pending (
  code TEXT PRIMARY KEY, after_day INTEGER NOT NULL, revision BIGINT NOT NULL
);

-- 升级前的估值无法判断是否漏算了旧财报，首次按股票排入重算，不在启动时改行情。
INSERT INTO valuation_pending(code,after_day,revision)
  SELECT code,0,1 FROM (SELECT DISTINCT code FROM stock_fin_report) f
  WHERE NOT EXISTS (SELECT 1 FROM analytical_migration WHERE name='valuation_pending_v1')
    AND EXISTS (SELECT 1 FROM stock_share h WHERE h.code=f.code)
    AND EXISTS (SELECT 1 FROM stock_daily_ext e WHERE e.code=f.code AND e.total_mv IS NOT NULL)
    AND EXISTS (SELECT 1 FROM stock_bar b WHERE b.code=f.code AND b.d>=20150101)
  ON CONFLICT DO NOTHING;
INSERT INTO analytical_migration(name) VALUES ('valuation_pending_v1') ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS fin_file (
  name      TEXT PRIMARY KEY,
  period    TEXT NOT NULL,
  hash      TEXT NOT NULL,
  rows      INTEGER NOT NULL,
  synced_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS screener_snapshot (
  as_of TEXT NOT NULL,
  code TEXT NOT NULL,
  row_json TEXT NOT NULL,
  PRIMARY KEY (as_of, code)
);

CREATE TABLE IF NOT EXISTS factor_rank_daily (
  as_of TEXT NOT NULL,
  code TEXT NOT NULL,
  rank DOUBLE NOT NULL,
  PRIMARY KEY (as_of, code)
);

CREATE TABLE IF NOT EXISTS breadth_state (
  code       TEXT PRIMARY KEY,
  state_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS breadth_count (
  trade_date TEXT PRIMARY KEY,
  above      INTEGER NOT NULL,
  total      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS fund_nav (
  code    TEXT NOT NULL,
  d       INTEGER NOT NULL,
  nav     DOUBLE NOT NULL,
  acc_nav DOUBLE NOT NULL,
  source  TEXT NOT NULL,
  PRIMARY KEY (code, d)
);

CREATE TABLE IF NOT EXISTS crypto_bar (
  symbol   TEXT NOT NULL,
  interval TEXT NOT NULL,
  t        BIGINT NOT NULL,
  open     DOUBLE NOT NULL,
  high     DOUBLE NOT NULL,
  low      DOUBLE NOT NULL,
  close    DOUBLE NOT NULL,
  volume   DOUBLE NOT NULL,
  quote    DOUBLE NOT NULL,
  source   TEXT NOT NULL,
  PRIMARY KEY (symbol, interval, t)
);

CREATE TABLE IF NOT EXISTS crypto_funding (
  venue  TEXT NOT NULL,
  symbol TEXT NOT NULL,
  t      BIGINT NOT NULL,
  rate   DOUBLE NOT NULL,
  PRIMARY KEY (venue, symbol, t)
);

CREATE TABLE IF NOT EXISTS crypto_oi (
  venue  TEXT NOT NULL,
  symbol TEXT NOT NULL,
  period TEXT NOT NULL,
  t      BIGINT NOT NULL,
  oi     DOUBLE,
  oi_usd DOUBLE NOT NULL,
  PRIMARY KEY (venue, symbol, period, t)
);

CREATE TABLE IF NOT EXISTS crypto_lsr (
  venue     TEXT NOT NULL,
  symbol    TEXT NOT NULL,
  period    TEXT NOT NULL,
  t         BIGINT NOT NULL,
  ratio     DOUBLE NOT NULL,
  long_pct  DOUBLE,
  short_pct DOUBLE,
  PRIMARY KEY (venue, symbol, period, t)
);

-- 方案 M1：非 A 股市场（美股，以后港股复用）的证券主表、日线与公司行动。表名不带市场，market 列区分；
-- d / ex_date 是交易所当地日期 YYYY-MM-DD（不换算成北京日期）；布尔用 INTEGER 0/1，两种引擎同口径。
CREATE TABLE IF NOT EXISTS intl_security (
  market     TEXT NOT NULL,
  symbol     TEXT NOT NULL,
  exchange   TEXT NOT NULL,
  name_cn    TEXT NOT NULL,
  name_en    TEXT NOT NULL,
  sec_type   TEXT NOT NULL,
  currency   TEXT NOT NULL,
  lot        INTEGER NOT NULL,
  delisted   INTEGER NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (market, symbol)
);

CREATE TABLE IF NOT EXISTS intl_bar (
  market TEXT NOT NULL,
  symbol TEXT NOT NULL,
  d      TEXT NOT NULL,
  open   DOUBLE,
  high   DOUBLE,
  low    DOUBLE,
  close  DOUBLE NOT NULL,
  volume DOUBLE,
  amount DOUBLE,
  source TEXT NOT NULL,
  PRIMARY KEY (market, symbol, d)
);

CREATE TABLE IF NOT EXISTS intl_action (
  market      TEXT NOT NULL,
  symbol      TEXT NOT NULL,
  ex_date     TEXT NOT NULL,
  split_ratio DOUBLE,
  cash_div    DOUBLE,
  source      TEXT NOT NULL,
  PRIMARY KEY (market, symbol, ex_date)
);

-- v8-G2（方案 4.5、C2）：自选美股每个美东定稿日一行估值快照（插件 fundamentals.snapshot，腾讯口径）。本轮只存不显示，
-- 存满 1 年再出“近 1 年 PE 分位”。d 是美东日期；缺的字段为 NULL（不用 0 冒充）；dividend_yield 是百分数（0.33 表示 0.33%）。
CREATE TABLE IF NOT EXISTS intl_valuation (
  market         TEXT NOT NULL,
  symbol         TEXT NOT NULL,
  d              TEXT NOT NULL,
  market_cap     DOUBLE,
  pe_ttm         DOUBLE,
  pb             DOUBLE,
  dividend_yield DOUBLE,
  source         TEXT NOT NULL,
  PRIMARY KEY (market, symbol, d)
);

CREATE TABLE IF NOT EXISTS pm_price (
  token TEXT NOT NULL,
  t     BIGINT NOT NULL,
  p     DOUBLE NOT NULL,
  PRIMARY KEY (token, t)
);

-- v8-G5：永续主动买卖比（kind='taker'，long_side/short_side 为主动买入/卖出量，币数）与
-- 大户持仓多空比（kind='top_position'，long_side/short_side 为多/空持仓占比 0–1，OKX 只给比值时为 NULL）。
CREATE TABLE IF NOT EXISTS crypto_flow (
  venue      TEXT NOT NULL,
  symbol     TEXT NOT NULL,
  kind       TEXT NOT NULL,
  period     TEXT NOT NULL,
  t          BIGINT NOT NULL,
  ratio      DOUBLE NOT NULL,
  long_side  DOUBLE,
  short_side DOUBLE,
  PRIMARY KEY (venue, symbol, kind, period, t)
);
`

const cryptoBarVenueMarketMigration = "crypto_bar_venue_market_v2"

// migrateCryptoBarVenueMarket 将旧版 crypto_bar 原子迁移到带交易所与市场维度的主键。
// DuckDB 的主键不能原地修改，因此整段 DDL 与数据复制都在同一个事务中完成。
func (s *Store) migrateCryptoBarVenueMarket() error {
	ctx := context.Background()
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	var done bool
	if err := s.duckRead.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM analytical_migration WHERE name=?)`, cryptoBarVenueMarketMigration).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}

	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info('crypto_bar')`)
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk any
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		columns[strings.ToLower(name)] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !columns["venue"] || !columns["market"] {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE crypto_bar_v2 (
  venue    TEXT NOT NULL,
  market   TEXT NOT NULL,
  symbol   TEXT NOT NULL,
  interval TEXT NOT NULL,
  t        BIGINT NOT NULL,
  open     DOUBLE NOT NULL,
  high     DOUBLE NOT NULL,
  low      DOUBLE NOT NULL,
  close    DOUBLE NOT NULL,
  volume   DOUBLE NOT NULL,
  quote    DOUBLE NOT NULL,
  source   TEXT NOT NULL,
  PRIMARY KEY (venue, market, symbol, interval, t)
)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO crypto_bar_v2(venue,market,symbol,interval,t,open,high,low,close,volume,quote,source)
SELECT source, 'spot', symbol, interval, t, open, high, low, close, volume, quote, source FROM crypto_bar`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE crypto_bar`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE crypto_bar_v2 RENAME TO crypto_bar`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO analytical_migration(name) VALUES (?) ON CONFLICT DO NOTHING`, cryptoBarVenueMarketMigration); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateCryptoOINullable 把 crypto_oi.oi 放开为可空（RN2：OKX rubik 无币本位持仓量，0 不能冒充真实值）。
// 新库建表即可空；旧库经 PRAGMA 检查后 DROP NOT NULL，幂等可重复执行。
func (s *Store) migrateCryptoOINullable() error {
	ctx := context.Background()
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	rows, err := s.duckRead.QueryContext(ctx, `PRAGMA table_info('crypto_oi')`)
	if err != nil {
		return err
	}
	found, notNull := false, false
	for rows.Next() {
		var cid int
		var name, typ string
		var nn, defaultValue, pk any
		if err := rows.Scan(&cid, &name, &typ, &nn, &defaultValue, &pk); err != nil {
			rows.Close()
			return err
		}
		if strings.EqualFold(name, "oi") {
			found = true
			switch v := nn.(type) {
			case bool:
				notNull = v
			case int64:
				notNull = v != 0
			}
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !found || !notNull {
		return nil
	}
	_, err = s.duck.ExecContext(ctx, `ALTER TABLE crypto_oi ALTER COLUMN oi DROP NOT NULL`)
	return err
}

const tickSchema = `
CREATE TABLE IF NOT EXISTS pm_book_token (
  id    INTEGER PRIMARY KEY,
  token TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS pm_book (
  k    INTEGER NOT NULL,
  t    BIGINT NOT NULL,
  bids TEXT NOT NULL,
  asks TEXT NOT NULL,
  PRIMARY KEY (k, t)
);

CREATE INDEX IF NOT EXISTS pm_book_t ON pm_book(t);

CREATE TABLE IF NOT EXISTS pm_spot (
  symbol TEXT NOT NULL,
  t      BIGINT NOT NULL,
  p      DOUBLE NOT NULL,
  PRIMARY KEY (symbol, t)
);
`

// DBEngineStats 返回三库冷热分层存储路径、磁盘体积与本地 Parquet 快照列表。
type DBEngineStats struct {
	MetaEngine string         `json:"metaEngine"`
	MetaPath   string         `json:"metaPath"`
	MetaBytes  int64          `json:"metaBytes"`
	DuckEngine string         `json:"duckEngine"`
	DuckPath   string         `json:"duckPath"`
	DuckBytes  int64          `json:"duckBytes"`
	TickEngine string         `json:"tickEngine"`
	TickPath   string         `json:"tickPath"`
	TickBytes  int64          `json:"tickBytes"`
	Snapshots  []SnapshotInfo `json:"snapshots,omitempty"`
	// SnapshotSupported：这个版本能不能导出、导入行情快照（只有 DuckDB 版能）。
	SnapshotSupported bool `json:"snapshotSupported"`
}

func fileWithWALSize(p string) int64 {
	if p == "" || p == ":memory:" || strings.HasPrefix(p, "file::memory:") {
		return 0
	}
	var sum int64
	for _, sfx := range []string{"", ".wal", "-wal"} {
		if st, err := os.Stat(p + sfx); err == nil {
			sum += st.Size()
		}
	}
	return sum
}

func (s *Store) EngineStats() DBEngineStats {
	snaps, _ := s.ListSnapshots()
	return DBEngineStats{
		MetaEngine: "SQLite (WAL 元数据)",
		MetaPath:   s.path,
		MetaBytes:  fileWithWALSize(s.path),
		DuckEngine: AnalyticalEngine + " (投研主库)",
		DuckPath:   s.duckPath,
		DuckBytes:  fileWithWALSize(s.duckPath),
		TickEngine: AnalyticalEngine + " (高频盘口库)",
		TickPath:   s.tickPath,
		TickBytes:  fileWithWALSize(s.tickPath),
		Snapshots:  snaps,

		SnapshotSupported: SnapshotSupported,
	}
}

func sqliteHasTable(ctx context.Context, db *sql.DB, name string) bool {
	var n int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0
}

// copyTableStream 使用显式大事务分块复制（每 40,000 行提交一次事务，较逐批自动提交提速 20~50 倍），并实时输出百分比进度日志。
func copyTableStream(ctx context.Context, src, dst *sql.DB, dstLabel, table, selectCols, insertSQL string, colCount, batchRows int) (int, error) {
	var cnt int
	if err := src.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&cnt); err != nil || cnt == 0 {
		return 0, err
	}
	log.Printf("store/duckdb: 正在迁移旧表 %s（%d 行）→ %s …", table, cnt, dstLabel)
	rows, err := src.QueryContext(ctx, "SELECT "+selectCols+" FROM "+table)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	tuple := "(" + strings.TrimSuffix(strings.Repeat("?,", colCount), ",") + ")"
	args := make([]any, 0, batchRows*colCount)
	copied := 0
	const txCommitRows = 40_000

	var tx *sql.Tx
	inTxRows := 0
	ensureTx := func() error {
		if tx != nil {
			return nil
		}
		var err error
		tx, err = dst.BeginTx(ctx, nil)
		inTxRows = 0
		return err
	}
	commitTx := func() error {
		if tx == nil {
			return nil
		}
		err := tx.Commit()
		tx = nil
		inTxRows = 0
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	nextMile := 20
	flush := func(tuples int) error {
		if tuples == 0 {
			return nil
		}
		if err := ensureTx(); err != nil {
			return err
		}
		var sb strings.Builder
		sb.WriteString(insertSQL)
		sb.WriteString(" VALUES ")
		for i := range tuples {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(tuple)
		}
		sb.WriteString(" ON CONFLICT DO NOTHING")
		_, err := tx.ExecContext(ctx, sb.String(), args...)
		args = args[:0]
		if err != nil {
			return err
		}
		inTxRows += tuples
		if inTxRows >= txCommitRows {
			if err := commitTx(); err != nil {
				return err
			}
		}
		if cnt >= 100_000 {
			pct := copied * 100 / cnt
			if pct >= nextMile && nextMile < 100 {
				log.Printf("store/duckdb:   ↳ %s 进度 %d%%（%d / %d 行）", table, pct, copied, cnt)
				for nextMile <= pct {
					nextMile += 20
				}
			}
		}
		return nil
	}

	tuples := 0
	scanBuf := make([]any, colCount)
	scanPtrs := make([]any, colCount)
	for i := range colCount {
		scanPtrs[i] = &scanBuf[i]
	}
	for rows.Next() {
		if err := rows.Scan(scanPtrs...); err != nil {
			return copied, err
		}
		for i := range colCount {
			args = append(args, scanBuf[i])
		}
		tuples++
		copied++
		if tuples >= batchRows {
			if err := flush(tuples); err != nil {
				return copied, fmt.Errorf("migrate %s: %w", table, err)
			}
			tuples = 0
		}
	}
	if err := rows.Err(); err != nil {
		return copied, err
	}
	if err := flush(tuples); err != nil {
		return copied, fmt.Errorf("migrate %s: %w", table, err)
	}
	if err := commitTx(); err != nil {
		return copied, fmt.Errorf("commit %s: %w", table, err)
	}
	return copied, nil
}

// migrateLegacyToDuckDB 将旧版主库中的时序表迁入市场库。盘口三表统一由 migrateTickSplitV1 处理。
func (s *Store) migrateLegacyToDuckDB() error {
	ctx := context.Background()
	done, err := s.Setting(ctx, "duckdb.migrated_v1")
	if err != nil || done == "1" {
		return err
	}
	if isMemoryPath(s.path) {
		_ = s.SetSetting(ctx, "duckdb.tick_split_v1", "1")
		_ = s.SetSetting(ctx, "sqlite.vacuum_after_duck_v1", "1")
		return s.SetSetting(ctx, "duckdb.migrated_v1", "1")
	}

	began := time.Now()
	totalMigrated := 0

	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	type migSpec struct {
		dst              *sql.DB
		dstLabel         string
		table, cols, ins string
		ncols, batch     int
	}
	specs := []migSpec{
		{s.duck, s.duckPath, "raw_metric", "metric, trade_date, source, value, fetched_at", "INSERT INTO raw_metric(metric,trade_date,source,value,fetched_at)", 5, 1000},
		{s.duck, s.duckPath, "stock_bar", "code, d, close, mult, source", "INSERT INTO stock_bar(code,d,close,mult,source)", 5, 1500},
		{s.duck, s.duckPath, "stock_daily_ext", "code, d, open, high, low, volume, amount, pe_ttm, pb, total_mv, float_mv", "INSERT INTO stock_daily_ext(code,d,open,high,low,volume,amount,pe_ttm,pb,total_mv,float_mv)", 11, 700},
		{s.duck, s.duckPath, "breadth_state", "code, state_json", "INSERT INTO breadth_state(code,state_json)", 2, 800},
		{s.duck, s.duckPath, "breadth_count", "trade_date, above, total", "INSERT INTO breadth_count(trade_date,above,total)", 3, 1000},
		{s.duck, s.duckPath, "fund_nav", "code, d, nav, acc_nav, source", "INSERT INTO fund_nav(code,d,nav,acc_nav,source)", 5, 1000},
		{s.duck, s.duckPath, "crypto_bar", "symbol, interval, t, open, high, low, close, volume, quote, source", "INSERT INTO crypto_bar(symbol,interval,t,open,high,low,close,volume,quote,source)", 10, 800},
		{s.duck, s.duckPath, "pm_price", "token, t, p", "INSERT INTO pm_price(token,t,p)", 3, 1500},
	}
	for _, sp := range specs {
		if !sqliteHasTable(ctx, s.db, sp.table) {
			continue
		}
		var n int
		if sp.table == "crypto_bar" && cryptoBarHasVenue(ctx, sp.dst) {
			n, err = copyLegacyCryptoBar(ctx, s.db, sp.dst)
		} else {
			n, err = copyTableStream(ctx, s.db, sp.dst, sp.dstLabel, sp.table, sp.cols, sp.ins, sp.ncols, sp.batch)
		}
		if err != nil {
			return err
		}
		totalMigrated += n
		if _, err := s.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+sp.table); err != nil {
			return fmt.Errorf("删除已迁移的旧表 %s: %w", sp.table, err)
		}
	}
	if totalMigrated > 0 {
		log.Printf("store/duckdb: 历史时序数据无损迁移完成，共 %d 行，耗时 %v", totalMigrated, time.Since(began).Round(time.Millisecond))
	}
	return s.SetSettings(ctx, map[string]string{"duckdb.migrated_v1": "1", "duckdb.tick_split_v1": "0"})
}

func cryptoBarHasVenue(ctx context.Context, db *sql.DB) bool {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info('crypto_bar')`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, defaultValue, pk any
		if rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk) == nil && strings.EqualFold(name, "venue") {
			return true
		}
	}
	return false
}

func copyLegacyCryptoBar(ctx context.Context, src, dst *sql.DB) (int, error) {
	rows, err := src.QueryContext(ctx, `SELECT symbol, interval, t, open, high, low, close, volume, quote, source FROM crypto_bar`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	count := 0
	for rows.Next() {
		var symbol, interval, source string
		var t int64
		var open, high, low, closePrice, volume, quote float64
		if err := rows.Scan(&symbol, &interval, &t, &open, &high, &low, &closePrice, &volume, &quote, &source); err != nil {
			return count, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO crypto_bar(venue,market,symbol,interval,t,open,high,low,close,volume,quote,source)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, source, "spot", symbol, interval, t, open, high, low, closePrice, volume, quote, source); err != nil {
			return count, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	return count, tx.Commit()
}

// migrateTickSplitV1 将元库、市场库和独立旧库的盘口合并到同一目标。早期版本有可能
// 只把元库迁完就写了 split 标记，因此升级后还要检查一次两个库中的残留表。
func (s *Store) migrateTickSplitV1() error {
	if isMemoryPath(s.path) {
		return nil
	}
	ctx := context.Background()
	done, err := s.Setting(ctx, "duckdb.tick_split_v1")
	if err != nil {
		return err
	}
	merged, err := s.Setting(ctx, "duckdb.tick_merge_v2")
	if err != nil {
		return err
	}
	source, err := s.Setting(ctx, "duckdb.legacy_tick_source")
	if err != nil {
		return err
	}
	legacy := s.legacyTickPath
	if legacy == "" && source == "" {
		legacy = DefaultLegacyTickSQLitePath(s.path)
		if _, err := os.Stat(legacy); os.IsNotExist(err) {
			legacy = ""
		} else if err != nil {
			return err
		}
	} else if legacy == source {
		legacy = ""
	}
	if legacy == "" && done == "1" && merged == "1" {
		return nil
	}
	if err := s.mergeTickSources(ctx, legacy); err != nil {
		log.Printf("store/duckdb: 跳过未完成的旧盘口迁移，请核对旧库，下次启动重试：%v", err)
		return s.SetSettings(ctx, map[string]string{"duckdb.legacy_tick_pending": "1", "duckdb.tick_merge_v2": "0"})
	}
	settings := map[string]string{"duckdb.tick_split_v1": "1", "duckdb.tick_merge_v2": "1", "duckdb.legacy_tick_pending": "0"}
	if s.legacyTickPath != "" {
		settings["duckdb.legacy_tick_source"] = s.legacyTickPath
	}
	return s.SetSettings(ctx, settings)
}

// 所有来源共用一个写事务，各自独立解析短键。目标提交前不清源。若提交后清源中断，
// 重试只接受内容完全一致的重复记录，有冲突就保留来源。
func (s *Store) mergeTickSources(ctx context.Context, legacy string) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	s.tickWriteMu.Lock()
	defer s.tickWriteMu.Unlock()
	meta, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer meta.Rollback()
	market, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer market.Rollback()
	dst, err := s.tick.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	if err := copyLegacyTicks(ctx, meta, dst, false, false); err != nil {
		return fmt.Errorf("元库: %w", err)
	}
	if err := copyLegacyTicks(ctx, market, dst, AnalyticalEngine == "duckdb", false); err != nil {
		return fmt.Errorf("市场库: %w", err)
	}
	if legacy != "" {
		if s.legacyTickPath == "" {
			if _, err := os.Lstat(legacy + ".migrated.bak"); !os.IsNotExist(err) {
				return fmt.Errorf("不能覆盖旧盘口备份 %s.migrated.bak", legacy)
			}
		}
		if err := copyExternalTicks(ctx, legacy, dst); err != nil {
			return fmt.Errorf("独立旧库: %w", err)
		}
	}
	if err := dst.Commit(); err != nil {
		return err
	}
	for _, src := range []*sql.Tx{meta, market} {
		for _, table := range []string{"pm_book", "pm_book_token", "pm_spot"} {
			if _, err := src.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
				return err
			}
		}
	}
	if err := market.Commit(); err != nil {
		return err
	}
	if err := meta.Commit(); err != nil {
		return err
	}
	if legacy != "" && s.legacyTickPath == "" {
		return os.Rename(legacy, legacy+".migrated.bak")
	}
	return nil
}

func copyExternalTicks(ctx context.Context, path string, dst *sql.Tx) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	src, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer src.Rollback()
	if err := copyLegacyTicks(ctx, src, dst, false, true); err != nil {
		return err
	}
	return src.Commit()
}

// copyLegacyTicks 在一个事务中迁移三表。已有采集数据时，旧库中的短键可能已被不同合约占用。
func copyLegacyTicks(ctx context.Context, src, tx *sql.Tx, duck, required bool) error {
	keys := map[int64]int64{}
	var next int64
	if err := tx.QueryRowContext(ctx, nextBookKey).Scan(&next); err != nil {
		return err
	}
	existsSQL := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)"
	if duck {
		existsSQL = "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema='main' AND table_name=?)"
	}
	ids := map[string]int64{}
	existing, err := tx.QueryContext(ctx, "SELECT id,token FROM pm_book_token")
	if err != nil {
		return err
	}
	defer existing.Close()
	for existing.Next() {
		var id int64
		var token string
		if err := existing.Scan(&id, &token); err != nil {
			return err
		}
		ids[token] = id
	}
	if err := existing.Err(); err != nil {
		return err
	}

	found := false
	for _, sp := range []struct {
		table, cols, match string
		width              int
	}{
		{"pm_book_token", "id,token", "", 2},
		{"pm_book", "k,t,bids,asks", "i.k=d.k AND i.t=d.t AND i.bids=d.bids AND i.asks=d.asks", 4},
		{"pm_spot", "symbol,t,p", "i.symbol=d.symbol AND i.t=d.t AND i.p=d.p", 3},
	} {
		var present bool
		if err := src.QueryRowContext(ctx, existsSQL, sp.table).Scan(&present); err != nil {
			return err
		}
		if !present {
			continue
		}
		found = true
		rows, err := src.QueryContext(ctx, "SELECT "+sp.cols+" FROM "+sp.table)
		if err != nil {
			return err
		}
		defer rows.Close()
		// 空表直接插入，避免对大批首次导入的盘口逐批自连接。已有数据只跳过完全一致的行，
		// 同一主键的不同数据必须触发冲突，使整个目标事务回滚。
		prefix := "INSERT INTO " + sp.table + "(" + sp.cols + ") VALUES "
		suffix := ""
		var existingRows bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+sp.table+")").Scan(&existingRows); err != nil {
			return err
		}
		if existingRows && sp.match != "" {
			prefix = "WITH incoming(" + sp.cols + ") AS (VALUES "
			suffix = ") INSERT INTO " + sp.table + "(" + sp.cols + ") SELECT * FROM incoming i WHERE NOT EXISTS (SELECT 1 FROM " + sp.table + " d WHERE " + sp.match + ")"
		}
		batch := make([][]any, 0, duckBulkChunk)
		flush := func() error {
			err := bulkUpsert(ctx, tx, prefix, suffix, sp.width, batch, duckBulkChunk)
			batch = batch[:0]
			return err
		}
		for rows.Next() {
			row := make([]any, sp.width)
			switch sp.table {
			case "pm_book_token":
				var old int64
				var token string
				if err := rows.Scan(&old, &token); err != nil {
					return err
				}
				if _, dup := keys[old]; dup || token == "" {
					return fmt.Errorf("旧盘口合约映射无效，短键 %d", old)
				}
				if id, ok := ids[token]; ok {
					keys[old] = id
					continue
				}

				ids[token] = next
				keys[old] = next
				row[0], row[1] = next, token
				next++
			case "pm_book":
				var old int64
				if err := rows.Scan(&old, &row[1], &row[2], &row[3]); err != nil {
					return err
				}
				id, ok := keys[old]
				if !ok {
					return fmt.Errorf("旧盘口缺少短键 %d 对应的合约", old)
				}
				row[0] = id
			case "pm_spot":
				if err := rows.Scan(&row[0], &row[1], &row[2]); err != nil {
					return err
				}
			}

			batch = append(batch, row)
			if len(batch) == cap(batch) {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := flush(); err != nil {
			return err
		}
	}
	if required && !found {
		return fmt.Errorf("未找到旧盘口或现货表，请核对旧盘口库路径")
	}
	return nil
}

// vacuumMetaAfterMigrationV1 在完成大表拆离后自动对超过 32MB 的 SQLite 主库执行一次 VACUUM，释放数十万个空闲页回操作系统。
func (s *Store) vacuumMetaAfterMigrationV1() error {
	ctx := context.Background()
	done, err := s.Setting(ctx, "sqlite.vacuum_after_duck_v1")
	if err != nil || done == "1" {
		return err
	}
	if s.path == ":memory:" || strings.HasPrefix(s.path, "file::memory:") {
		return s.SetSetting(ctx, "sqlite.vacuum_after_duck_v1", "1")
	}
	before := fileWithWALSize(s.path)
	if before > 32*1024*1024 {
		log.Printf("store/sqlite: 正在回收元数据库 %s 空闲磁盘空间（当前 %.1f MB）…", s.path, float64(before)/(1024*1024))
		_, _ = s.db.ExecContext(ctx, `VACUUM`)
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		after := fileWithWALSize(s.path)
		log.Printf("store/sqlite: 元数据库空间回收完成：%.1f MB → %.1f MB", float64(before)/(1024*1024), float64(after)/(1024*1024))
	}
	return s.SetSetting(ctx, "sqlite.vacuum_after_duck_v1", "1")
}

func DefaultLegacyTickSQLitePath(path string) string {
	if path == "" || path == ":memory:" || strings.HasPrefix(path, "file::memory:") {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(path), ".db") {
		return path[:len(path)-3] + "-tick.db"
	}
	return path + "-tick.db"
}
