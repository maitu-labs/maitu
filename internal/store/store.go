// Package store 实现「SQLite 元数据小库 + DuckDB 投研分析仓 + DuckDB 高频盘口库」三库冷热物理分层：
//   - SQLite (s.db)：承载高频小事务 OLTP 元数据（系统配置、登录会话、插件状态、推送渠道、研究笔记、模拟账户委托、自选与选股预设）；
//   - DuckDB 投研主库 (s.duck)：承载中低频金融时序与分析大表（指标序列、个股日线、估值市值扩展、市场广度、基金净值、加密 K 线、预测市场价格历史）；
//   - DuckDB 高频盘口库 (s.tick)：独立承载秒级订单簿快照与现货 Tick（pm_book_token、pm_book、pm_spot），独立写锁与独立清理周期，绝不干扰主库。
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	ds "market-thermometer/internal/datasource"
)

const metaSchema = `
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT
);

CREATE TABLE IF NOT EXISTS signal_event (
  id INTEGER PRIMARY KEY, market TEXT, trade_date TEXT, params_version TEXT,
  event TEXT, payload_json TEXT, notified_at TEXT
);

CREATE TABLE IF NOT EXISTS job_run (
  id INTEGER PRIMARY KEY, job TEXT NOT NULL, trade_date TEXT, status TEXT NOT NULL,
  progress REAL, detail TEXT, started_at TEXT NOT NULL, finished_at TEXT
);

CREATE TABLE IF NOT EXISTS param_set (
  version TEXT PRIMARY KEY, name TEXT, params_json TEXT NOT NULL, is_active INT DEFAULT 0, created_at TEXT
);
CREATE TABLE IF NOT EXISTS notify_channel (
  id INTEGER PRIMARY KEY, kind TEXT NOT NULL, name TEXT, config_json TEXT NOT NULL, enabled INT DEFAULT 1
);
CREATE TABLE IF NOT EXISTS web_session (
  token_hash TEXT PRIMARY KEY, created_at TEXT NOT NULL, expires_at TEXT NOT NULL
);
`

// marketReadConns 是普通版行情库的只读连接数。
const marketReadConns = 8

// metaReadConns 是元数据库的只读连接数：首屏一次并发读十几项，其中三项资讯查询较重，留够余量给登录检查。
const metaReadConns = 8

type Store struct {
	db                *sql.DB    // SQLite 元数据小库（单连接，承载全部写入）
	readDB            *sql.DB    // SQLite 只读连接池（WAL 并发读，不被长写事务阻塞）；:memory: 时与 db 相同
	duck              *sql.DB    // DuckDB 投研时序主仓（日线/估值/宏观/基金/加密）
	tick              *sql.DB    // DuckDB 高频盘口专用库（pm_book / pm_spot）
	duckRead          *sql.DB    // 行情库读取：普通版（SQLite）的文件库是独立只读连接池，其余情况与 duck 相同
	tickRead          *sql.DB    // 盘口库读取，同上
	scans             *scanGate  // 普通版全市场扫描的名额（sqlite_scan.go）
	duckWriteMu       sync.Mutex // 串行化投研主库写入事务
	tickPruneGen      atomic.Uint64
	tickWriteMu       sync.Mutex // 独立串行化高频盘口库写入事务（不阻塞主库）
	strategyEditMu    sync.Mutex // 策略更新与模拟提案的最后一次核对、提交互斥
	simOrdersMu       sync.Mutex // 模拟盘的风控快照与委托提交必须串行
	cryptoSourceMu    sync.RWMutex
	cryptoSources     []string
	cryptoPerpSources []string // 永续读取的交易所优先顺序（X2）
	cryptoPrimary     string   // X3 默认交易所（auto/okx/binance），空按 auto
	path              string
	duckPath          string
	legacyTickPath    string      // 显式指定的旧 SQLite 盘口库
	tickPath          string      // 高频盘口库路径
	names             nameCache   // 证券名称进程内缓存（SecurityNames）
	pinyin            pinyinIndex // 拼音首字母搜索索引（V7 键盘精灵）
	newsCatMu         sync.Mutex  // V11 资讯分类用的行业板块名缓存
	newsIndustry      []string
	newsIndustryAt    time.Time
	// dataGen：指标原始值、打分、择时事件、参数集每写一次加 1（v4 P18：首页仓位卡等按数据版本缓存，写了就失效）。
	dataGen        atomic.Uint64
	pendingPrefix  string        // 每次打开独立分配的行情写入登记前缀
	versionLost    atomic.Bool   // 最近一次行情写入后选股数据版本没能加上（screener_version.go）
	shareGen       atomic.Uint64 // 已提交的股本变更，使云图基数失效
	factorFallback atomic.Pointer[factorResearchFallback]
	// offDayStock：指数日线非交易日检查里“某天全市场个股日线有没有数据”的缓存（index_offdays.go）。
	offDayStock offDayStockCache
}

// DataGeneration 是指标原始值、打分、择时事件与参数集的写入版本号：只增不减，任何一次写入（不论成败）都会变。
func (s *Store) DataGeneration() uint64 { return s.dataGen.Load() }

func (s *Store) bumpData() { s.dataGen.Add(1) }

// HoldDuckWriteLock 占用投研主库写锁并返回释放函数，供测试模拟启动预热等写入占锁、
// 验证读路径不被写锁阻塞（RP1）。生产代码不应调用。
func (s *Store) HoldDuckWriteLock() func() {
	s.duckWriteMu.Lock()
	return s.duckWriteMu.Unlock
}

// HoldWriteConn 占用元数据库唯一的写连接并返回释放函数，供测试模拟“一次提交在等磁盘落盘”，
// 验证首屏的只读查询不受影响。生产代码不应调用。
func (s *Store) HoldWriteConn(ctx context.Context) (func(), error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	return func() { _ = conn.Close() }, nil
}

// Open 打开（必要时创建）SQLite 元数据库、DuckDB 投研主库与 DuckDB 高频盘口库。
func Open(path string) (*Store, error) {
	return OpenWithTick(path, "")
}

type migrationStep struct {
	name string
	f    func() error
}

// migrations 是启动时按顺序执行的迁移，每一步都可以重复执行。增删或改名后要更新 schemaFingerprint（schema_version.go）。
func (st *Store) migrations() []migrationStep {
	return []migrationStep{
		{"scores", st.migrateScores},
		{"index-ohlc", st.migrateIndexOHLC},
		{"fundamental-source", st.migrateFundamentalSource},
		{"breadth", st.migrateBreadth},
		{"funds", st.migrateFunds},
		{"notify", st.migrateNotify},
		{"login-device", st.migrateLoginDevice},
		{"securities", st.migrateSecurities},
		{"portfolio", st.migratePortfolio},
		{"sim", st.migrateSim},
		{"pm", st.migratePM},
		{"pmsim", st.migratePMSim},
		{"pmsignal", st.migratePMSignal},
		{"audit", st.migrateAudit},
		{"api-token", st.migrateAPIToken},
		{"pmproposal", st.migratePMProposal},
		{"notes", st.migrateNotes},
		{"research-brief", st.migrateResearchBriefs},
		{"pmwhale", st.migratePMWhale},
		{"stockwatch", st.migrateStockWatch},
		{"screener-preset", st.migrateScreenerPresets},
		{"preset-screen-step", st.migratePresetScreenSteps}, // 内置选股方案回测的逐期筛选结果，超时后接着算
		{"custom-strategy", st.migrateCustomStrategy},
		{"price-alerts", st.migrateAlerts},
		{"composite-alerts", st.migrateCompositeAlerts},
		{"multifactor", st.migrateMultiFactor},
		{"corporate-events", st.migrateCorporateEvents},
		{"appconfig", st.migrateAppConfig},
		{"news-per-minute-v7", st.migrateNewsPerMinuteV7}, // v7 N1：资讯每分钟上限旧默认 3 → 不限制（一次性）
		{"ai-usage", st.migrateAIUsage},
		{"ai-chat", st.migrateAIChat},
		{"ai-insight", st.migrateAIInsight}, // v4 P2 AI 解读缓存与按位置的每日上限
		{"plugins", st.migratePlugins},
		{"trade-calendar", st.migrateTradeCalendar},
		{"market-calendar", st.migrateMarketCalendar},  // 方案 M1：非 A 股市场日历（美股等）
		{"minute-day-cache", st.migrateMinuteDayCache}, // 日 K 双击弹出的历史某日分时缓存
		{"source-health", st.migrateSourceHealth},
		{"news", st.migrateNews},
		{"tdx-boards", st.migrateBoards},
		{"ths-datasets", st.migrateThs},            // T2 专题数据集（涨停池、异动原因、同花顺板块）
		{"index-members", st.migrateIndexMembers},  // v4 P4 指数成分名单
		{"news-category", st.migrateNewsCategory},  // 依赖 news 与 tdx-boards（行业板块名参与分类）
		{"news-mine-held", st.migrateNewsMineHeld}, // v7 N2b：资讯“与我相关”纳入模拟盘持仓；依赖 news、sim、securities
		{"signal-log", st.migrateSignalLog},
		{"duckdb-legacy", st.migrateLegacyToDuckDB},
		{"crypto-bar-venue-market", st.migrateCryptoBarVenueMarket},
		{"crypto-oi-nullable", st.migrateCryptoOINullable},
		{"stock-ext-ohlc", st.sanitizeStockDailyExt},
		{"duckdb-tick-split", st.migrateTickSplitV1},
		{"sqlite-post-migrate-vacuum", st.vacuumMetaAfterMigrationV1},
		{"intl-events", st.migrateIntlEvents},         // v8-G3：美股财报日、一致预期与同步状态（mt.db，不进 corporate_event）
		{"intl-financials", st.migrateIntlFinancials}, // v8-G3b：美股季度财务（取数状态用上一行 G3a 的 intl_fetch_state）
	}
}

// OpenWithTick 打开三库冷热分层存储（tickOverride 为空或旧 .db 后缀时自动推导为独立 tick.duckdb）。
func OpenWithTick(path, tickOverride string) (*Store, error) {
	ctx := context.Background()
	schema, err := checkSchemaBeforeOpen(ctx, path)
	if err != nil {
		return nil, err
	}
	duckPath, tickPath := AnalyticalPaths(path, tickOverride)
	legacyTick := explicitLegacyTick(tickOverride)
	if legacyTick != "" {
		legacyTick, err = filepath.Abs(legacyTick)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(legacyTick); os.IsNotExist(err) && legacyTickCompleted(path, legacyTick, tickPath) {
			legacyTick = ""
		} else if err != nil {
			return nil, fmt.Errorf("请核对旧盘口库路径，迁移完成后可移除 -tick-db 配置: %w", err)
		}
	}
	openSQLite := func(p string, pragmas string) (*sql.DB, error) {
		if !isMemoryPath(p) {
			p = "file:" + filepath.ToSlash(p) + "?" + pragmas
		}
		db, err := sql.Open("sqlite", p)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		return db, nil
	}
	if dir := filepath.Dir(path); !isMemoryPath(path) && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	restrictMetaFile(path)
	db, err := openSQLite(path, "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if err := prepareAnalyticalFiles(duckPath, tickPath); err != nil {
		db.Close()
		return nil, err
	}
	duck, err := openAnalyticalDB(duckPath, marketDB)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open analytical db (%s): %w", AnalyticalEngine, err)
	}
	tick, err := openAnalyticalDB(tickPath, tickDB)
	if err != nil {
		duck.Close()
		db.Close()
		return nil, fmt.Errorf("open tick db (%s): %w", AnalyticalEngine, err)
	}
	st := &Store{db: db, readDB: db, duck: duck, tick: tick, duckRead: duck, tickRead: tick,
		scans: newScanGate(1), path: path, duckPath: duckPath, tickPath: tickPath, legacyTickPath: legacyTick}
	closeAll := func() {
		tick.Close()
		duck.Close()
		db.Close()
	}
	if _, err := db.Exec(metaSchema); err != nil {
		closeAll()
		return nil, fmt.Errorf("migrate meta: %w", err)
	}
	// 分析库被别的进程占用时要在写升级标记之前退出，否则一次打不开就会让旧程序也拒绝这个库。
	for _, a := range []*sql.DB{duck, tick} {
		if err := a.PingContext(ctx); err != nil {
			closeAll()
			return nil, fmt.Errorf("open analytical db (%s): %w", AnalyticalEngine, err)
		}
	}
	if err := st.beginSchemaUpgrade(ctx, schema); err != nil {
		closeAll()
		return nil, fmt.Errorf("记录数据结构升级开始: %w", err)
	}
	if _, err := duck.Exec(marketSchema()); err != nil {
		closeAll()
		return nil, fmt.Errorf("migrate analytical schema: %w", err)
	}
	if _, err := tick.Exec(tickSchema); err != nil {
		closeAll()
		return nil, fmt.Errorf("migrate tick schema: %w", err)
	}
	logAnalyticalSettings(duckPath, duck, tick)
	for _, fn := range st.migrations() {
		if err := fn.f(); err != nil {
			closeAll()
			return nil, fmt.Errorf("migrate %s: %w", fn.name, err)
		}
	}
	if err := st.recoverScreenerWrite(ctx); err != nil {
		closeAll()
		return nil, fmt.Errorf("恢复行情版本: %w", err)
	}
	if err := st.finishSchemaUpgrade(ctx, schema); err != nil {
		closeAll()
		return nil, fmt.Errorf("数据结构升级已执行但版本号没有写入，重新启动会接着完成: %w", err)
	}
	readDB, err := openSQLiteReadPool(path)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("open sqlite read pool: %w", err)
	}
	if readDB != nil {
		st.readDB = readDB
	}
	duckRead, err := openAnalyticalReadPool(duckPath)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("open market read pool: %w", err)
	}
	if duckRead != nil {
		duckRead.SetMaxOpenConns(marketReadConns)
		duckRead.SetMaxIdleConns(marketReadConns / 2)
		st.duckRead, st.scans = duckRead, newScanGate(scanWorkers())
	}
	tickRead, err := openAnalyticalReadPool(tickPath)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("open tick read pool: %w", err)
	}
	if tickRead != nil {
		st.tickRead = tickRead
	}
	return st, nil
}

// openSQLiteReadPool 为文件型 SQLite 打开独立只读连接池（WAL 模式下读不阻塞写、写不阻塞读）。
// 内存库无法跨连接共享，返回 nil 由调用方降级为共享写连接。
func openSQLiteReadPool(path string) (*sql.DB, error) {
	if path == ":memory:" || strings.HasPrefix(path, "file::memory:") {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(metaReadConns)
	db.SetMaxIdleConns(metaReadConns / 2)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return db, nil
}

func (s *Store) Close() error {
	var e0, e1, e2, e3 error
	// 先关只读池，最后关写连接：最后一个连接关闭时 SQLite 才会把 WAL 并回主文件。
	for _, p := range [][2]*sql.DB{{s.readDB, s.db}, {s.duckRead, s.duck}, {s.tickRead, s.tick}} {
		if p[0] != nil && p[0] != p[1] {
			e0 = errors.Join(e0, p[0].Close())
		}
	}
	if s.tick != nil {
		e1 = s.tick.Close()
	}
	if s.duck != nil {
		e2 = s.duck.Close()
	}
	if s.db != nil {
		e3 = s.db.Close()
	}
	return errors.Join(e0, e1, e2, e3)
}

// Paths 返回 SQLite 元数据库与高频 Tick 库路径。
func (s *Store) Paths() (mainPath, tickPath string) { return s.path, s.tickPath }

// AllPaths 返回三库完整路径（SQLite 元数据、DuckDB 投研主库、DuckDB 高频 Tick 库）。
func (s *Store) AllPaths() (metaPath, duckPath, tickPath string) {
	return s.path, s.duckPath, s.tickPath
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ---- raw_metric (DuckDB) ----

func (s *Store) UpsertPoints(ctx context.Context, metric ds.MetricID, source string, pts []ds.Point, fetchedAt time.Time) (int, error) {
	return s.writePoints(ctx, metric, source, pts, fetchedAt, false)
}

// ReplacePoints 在同一事务中替换指定来源的整段指标，包括重算后没有有效点的情况。
func (s *Store) ReplacePoints(ctx context.Context, metric ds.MetricID, source string, pts []ds.Point, fetchedAt time.Time) error {
	_, err := s.writePoints(ctx, metric, source, pts, fetchedAt, true)
	return err
}

func (s *Store) writePoints(ctx context.Context, metric ds.MetricID, source string, pts []ds.Point, fetchedAt time.Time, replace bool) (int, error) {
	if !replace && len(pts) == 0 {
		return 0, nil
	}
	defer s.bumpData()
	// 同一批次内按日期去重（保留最后一条），避免多行 VALUES 在同一语句内触发重复主键冲突
	dedup := make([]ds.Point, 0, len(pts))
	pos := make(map[string]int, len(pts))
	for _, p := range pts {
		if idx, ok := pos[p.Date]; ok {
			dedup[idx] = p
		} else {
			pos[p.Date] = len(dedup)
			dedup = append(dedup, p)
		}
	}

	var changes outcomeChanges
	day := -1
	if metric == ds.CNHS300TRClose && source == "csindex" {
		day = 0
		changes = outcomeChanges{}
	}
	err := s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		if day == 0 {
			// 抓取时间仍供数据健康页使用，回测只关心新增、修订或删除的实值。
			day = -1
			old, err := tx.QueryContext(ctx, `SELECT trade_date,value FROM raw_metric WHERE metric=? AND source=?`, string(metric), source)
			if err != nil {
				return err
			}
			defer old.Close()
			for old.Next() {
				var date string
				var value float64
				if err := old.Scan(&date, &value); err != nil {
					return err
				}
				i, ok := pos[date]
				if ok && dedup[i].Value == value {
					delete(pos, date)
				} else if !ok && replace {
					pos[date] = -1
				}
			}
			if err := old.Err(); err != nil {
				return err
			}
			for date := range pos {
				changes[""] = append(changes[""], date)
				if d := dateInt(date); day < 0 || d < day {
					day = d
				}
			}
		}
		if replace {
			if _, err := tx.ExecContext(ctx, `DELETE FROM raw_metric WHERE metric=? AND source=?`, string(metric), source); err != nil {
				return err
			}
		}
		rows := make([][]any, len(dedup))
		f := ts(fetchedAt)
		for i, p := range dedup {
			rows[i] = []any{string(metric), p.Date, source, p.Value, f}
		}
		return bulkUpsert(ctx, tx, `INSERT INTO raw_metric(metric,trade_date,source,value,fetched_at) VALUES `,
			` ON CONFLICT(metric,trade_date,source) DO UPDATE SET value=excluded.value, fetched_at=excluded.fetched_at`, 5, rows, 500)
	}, nil, changes)
	if err != nil {
		return 0, err
	}
	return len(dedup), nil
}

type Coverage struct {
	Metric    ds.MetricID `json:"metric"`
	Source    string      `json:"source"`
	First     string      `json:"first"`
	Last      string      `json:"last"`
	Count     int         `json:"count"`
	FetchedAt string      `json:"fetchedAt"`
}

func (s *Store) Coverage(ctx context.Context) ([]Coverage, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT metric, source, MIN(trade_date), MAX(trade_date), COUNT(*), MAX(fetched_at)
		FROM raw_metric GROUP BY metric, source ORDER BY metric, source`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Coverage
	for rows.Next() {
		var c Coverage
		if err := rows.Scan(&c.Metric, &c.Source, &c.First, &c.Last, &c.Count, &c.FetchedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) LastDate(ctx context.Context, metric ds.MetricID) (string, error) {
	var d sql.NullString
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(trade_date) FROM raw_metric WHERE metric=?`, string(metric)).Scan(&d)
	return d.String, err
}

func (s *Store) HasMetricDate(ctx context.Context, metric ds.MetricID, date string) (bool, error) {
	var exists bool
	err := s.duckRead.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM raw_metric WHERE metric=? AND trade_date=?)`, string(metric), date).Scan(&exists)
	return exists, err
}

func (s *Store) LatestPoint(ctx context.Context, metric ds.MetricID) (ds.Point, bool, error) {
	var p ds.Point
	err := s.duckRead.QueryRowContext(ctx, `SELECT trade_date, value FROM raw_metric WHERE metric=? ORDER BY trade_date DESC LIMIT 1`, string(metric)).Scan(&p.Date, &p.Value)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// LatestHS300PEForDisplay 仅允许最新收盘交易日显示成分股估算，同日中证正式值优先。
func (s *Store) LatestHS300PEForDisplay(ctx context.Context, date string) (ds.Point, bool, error) {
	var p ds.Point
	var source string
	err := s.duckRead.QueryRowContext(ctx, `SELECT trade_date,value,source FROM raw_metric
		WHERE metric=? AND value>0 AND trade_date<=? AND (source<>? OR trade_date=?)
		ORDER BY trade_date DESC, CASE WHEN source='csindex' THEN 0 WHEN source=? THEN 2 ELSE 1 END, source LIMIT 1`,
		string(ds.CNHS300PE), date, ds.HS300PEFallbackSource, date, ds.HS300PEFallbackSource).Scan(&p.Date, &p.Value, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, source == ds.HS300PEFallbackSource, err
}

func (s *Store) Series(ctx context.Context, metric ds.MetricID, source, from, to string) ([]ds.Point, error) {
	if to == "" {
		to = "9999-12-31"
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT trade_date, value FROM raw_metric
		WHERE metric=? AND source=? AND trade_date>=? AND trade_date<=? ORDER BY trade_date`,
		string(metric), source, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ds.Point
	for rows.Next() {
		var p ds.Point
		if err := rows.Scan(&p.Date, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- job_run (SQLite) ----

type JobRun struct {
	ID         int64   `json:"id"`
	Job        string  `json:"job"`
	Status     string  `json:"status"`
	Progress   float64 `json:"progress"`
	Detail     string  `json:"detail"`
	StartedAt  string  `json:"startedAt"`
	FinishedAt string  `json:"finishedAt"`
}

func (s *Store) JobStart(ctx context.Context, job string, now time.Time) (int64, error) {
	r, err := s.db.ExecContext(ctx, `INSERT INTO job_run(job,status,progress,started_at) VALUES(?, 'running', 0, ?)`, job, ts(now))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) JobFinish(ctx context.Context, id int64, status, detail string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_run SET status=?, progress=1, detail=?, finished_at=? WHERE id=?`,
		status, detail, ts(now), id)
	return err
}

func (s *Store) FailStaleJobs(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_run SET status='interrupted', finished_at=? WHERE status='running'`, ts(now))
	return err
}

func (s *Store) RecentJobs(ctx context.Context, limit int) ([]JobRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, job, status, COALESCE(progress,0), COALESCE(detail,''), started_at, COALESCE(finished_at,'')
		FROM job_run ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobRun
	for rows.Next() {
		var j JobRun
		if err := rows.Scan(&j.ID, &j.Job, &j.Status, &j.Progress, &j.Detail, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ---- web_session (SQLite) ----

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *Store) CreateSession(ctx context.Context, token string, now time.Time, ttl time.Duration) error {
	if err := insertSession(ctx, s.db, token, now, ttl); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_session WHERE expires_at < ?`, ts(now))
	return err
}

func insertSession(ctx context.Context, db sqliteExecutor, token string, now time.Time, ttl time.Duration) error {
	_, err := db.ExecContext(ctx, `INSERT INTO web_session(token_hash,created_at,expires_at) VALUES(?,?,?)`, hashToken(token), ts(now), ts(now.Add(ttl)))
	return err
}

func (s *Store) ValidSession(ctx context.Context, token string, now time.Time) (bool, error) {
	var exp string
	// 高频鉴权只读查询走只读池，避免被长写事务（如板块同步）阻塞全站请求
	err := s.readDB.QueryRowContext(ctx, `SELECT expires_at FROM web_session WHERE token_hash=?`, hashToken(token)).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return exp > ts(now), nil
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_session WHERE token_hash=?`, hashToken(token))
	return err
}

func (s *Store) DeleteAllSessions(ctx context.Context) error { return deleteAllSessions(ctx, s.db) }

// deleteAllSessions 撤销全部登录会话，并作废全部设备标识。
func deleteAllSessions(ctx context.Context, db sqliteExecutor) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM web_session`); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `DELETE FROM login_device`)
	return err
}
