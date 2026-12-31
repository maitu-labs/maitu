package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// V6 信号战绩：signal_log 在信号发出时点时留档（只追加，事后不可修改；修正时新增一条并在 supersedes 引用旧 id），
// signal_outcome 是由行情事后算出的前向表现（衍生数据，可随时重算覆盖）。
//
// 去重：同一 source 下 dedup_key 唯一。打分会被反复全量重算、异动缓冲会反复发布，钩子用 dedup_key 保证
// “同一个信号只记一次、以第一次发出为准”。
const signalLogSchema = `
CREATE TABLE IF NOT EXISTS signal_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  subject TEXT NOT NULL,
  emitted_at TEXT NOT NULL,
  trade_date TEXT NOT NULL,
  params_version TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT 'live',
  dedup_key TEXT NOT NULL,
  supersedes INTEGER,
  payload TEXT NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX IF NOT EXISTS signal_log_dedup ON signal_log(source, dedup_key);
CREATE INDEX IF NOT EXISTS signal_log_kind ON signal_log(kind, subject, trade_date);
CREATE INDEX IF NOT EXISTS signal_log_supersedes ON signal_log(supersedes);
CREATE TRIGGER IF NOT EXISTS signal_log_no_update BEFORE UPDATE ON signal_log
BEGIN SELECT RAISE(ABORT, 'signal_log is append-only'); END;
CREATE TRIGGER IF NOT EXISTS signal_log_no_delete BEFORE DELETE ON signal_log
BEGIN SELECT RAISE(ABORT, 'signal_log is append-only'); END;
CREATE TABLE IF NOT EXISTS signal_outcome (
  signal_id INTEGER NOT NULL,
  horizon INTEGER NOT NULL,
  entry_date TEXT NOT NULL,
  exit_date TEXT NOT NULL,
  ret REAL NOT NULL,
  excess REAL,
  hit INTEGER,
  max_dd REAL NOT NULL,
  evaluated_at TEXT NOT NULL,
  PRIMARY KEY (signal_id, horizon)
) WITHOUT ROWID;
`

// 信号类别。
const (
	SignalPosition = "position" // 收盘打分后的仓位建议
	SignalTiming   = "timing"   // 择时状态机事件
	SignalAlert    = "alert"    // 价格 / 指标告警触发
	SignalScreener = "screener" // 选股预设每日前 N 只
	SignalNews     = "news"     // 重要度 ≥2 且有关联证券的资讯簇
	SignalUnusual  = "unusual"  // 自选、持仓的盘中异动
	SignalStrategy = "strategy" // v6-W1b：跟踪中的策略目标仓位变化（subject 为策略 key，params_version 为 spec_version）
)

// SignalKinds 是全部信号类别（接口校验与总览用）。
var SignalKinds = []string{SignalPosition, SignalTiming, SignalAlert, SignalScreener, SignalNews, SignalUnusual, SignalStrategy}

// 信号来源：live 为上线后点时留档；backtest 预留给历史回放写入（目前回测部分即时计算，不落表）。
const (
	SignalSourceLive     = "live"
	SignalSourceBacktest = "backtest"
)

// SignalRecord 是 signal_log 的一行。
type SignalRecord struct {
	ID            int64           `json:"id"`
	Kind          string          `json:"kind"`
	Subject       string          `json:"subject"`
	EmittedAt     time.Time       `json:"emittedAt"`
	TradeDate     string          `json:"tradeDate"` // 信号所属交易日（北京时间 YYYY-MM-DD）
	ParamsVersion string          `json:"paramsVersion,omitempty"`
	Source        string          `json:"source"`
	DedupKey      string          `json:"-"`
	Supersedes    int64           `json:"supersedes,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// SignalOutcome 是一条信号在某个前瞻期（交易日数）的表现。收益为小数。
type SignalOutcome struct {
	MarketCodes        []string // 评估实际用到的证券，含行业抽样与组合对照。旧记录从信号本身取。
	MissingTotalReturn bool     // 缺少中证全收益实值，保留待重算标记，不参与汇总
	EqualEstimate      bool     // 缺少原始目标权重的策略按等权估算
	SignalID           int64
	Horizon            int
	EntryDate          string
	ExitDate           string
	Ret                float64  // 按信号方向 / 仓位折算后的收益
	Excess             *float64 // 选股与多因子对照沪深300 全收益；标的就是沪深300 的方向信号没有超额
	Hit                *bool    // 方向是否命中；没有方向的信号为 nil
	MaxDD              float64  // 期间最大回撤（≤0）
}

func (s *Store) migrateSignalLog() error {
	if _, err := s.db.Exec(signalLogSchema); err != nil {
		return err
	}
	// 旧策略结果没有计算口径，保留到重新评估完成，期间不参与汇总。
	if err := s.addColumnIfMissing("signal_outcome", "equal_estimate", "INTEGER"); err != nil {
		return err
	}
	if err := s.addColumnIfMissing("signal_outcome", "tr_ready", "INTEGER"); err != nil {
		return err
	}
	return s.addColumnIfMissing("signal_outcome", "market_codes", "TEXT")
}

var errSignalInvalid = errors.New("signal_log: kind、subject、trade_date、dedup_key 不能为空")

// AppendSignal 追加一条信号；同一 source 下 dedup_key 已存在时不写入，返回 inserted=false。
func (s *Store) AppendSignal(ctx context.Context, rec SignalRecord) (id int64, inserted bool, err error) {
	if rec.Kind == "" || rec.Subject == "" || rec.TradeDate == "" || rec.DedupKey == "" {
		return 0, false, errSignalInvalid
	}
	if rec.Source == "" {
		rec.Source = SignalSourceLive
	}
	payload := strings.TrimSpace(string(rec.Payload))
	if payload == "" {
		payload = "{}"
	}
	if !json.Valid([]byte(payload)) {
		return 0, false, errors.New("signal_log: payload 不是合法 JSON")
	}
	var supersedes any
	if rec.Supersedes > 0 {
		supersedes = rec.Supersedes
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO signal_log(kind,subject,emitted_at,trade_date,params_version,source,dedup_key,supersedes,payload)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(source,dedup_key) DO NOTHING`,
		rec.Kind, rec.Subject, ts(rec.EmittedAt), rec.TradeDate, rec.ParamsVersion, rec.Source, rec.DedupKey, supersedes, payload)
	if err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return 0, false, err
	}
	id, err = res.LastInsertId()
	return id, err == nil, err
}

// tr_ready 为空是旧结果，0 表示缺中证全收益，1 表示新口径。只对选股与多因子要求全收益。
// market_codes 为空串表示行情订正后待重算，NULL 为未留存证券名单的旧记录。
const currentOutcome = `(o.market_codes IS NOT '' AND (COALESCE(o.tr_ready,0)=1 OR (s.kind!='screener' AND (s.kind!='strategy' OR COALESCE(json_extract(s.payload,'$.kind'),'')!='multifactor'))) AND (s.kind!='strategy' OR o.equal_estimate IS NOT NULL OR COALESCE(json_extract(s.payload,'$.kind'),'') NOT IN ('rotation','multifactor')))`

const signalActive = `NOT EXISTS (SELECT 1 FROM signal_log c WHERE c.supersedes = s.id)`

func scanSignal(row interface{ Scan(...any) error }) (SignalRecord, error) {
	var rec SignalRecord
	var emitted, payload string
	var supersedes sql.NullInt64
	if err := row.Scan(&rec.ID, &rec.Kind, &rec.Subject, &emitted, &rec.TradeDate, &rec.ParamsVersion, &rec.Source, &rec.DedupKey, &supersedes, &payload); err != nil {
		return rec, err
	}
	rec.EmittedAt, _ = time.Parse(time.RFC3339, emitted)
	rec.Supersedes = supersedes.Int64
	rec.Payload = json.RawMessage(payload)
	return rec, nil
}

const signalColumns = `s.id,s.kind,s.subject,s.emitted_at,s.trade_date,s.params_version,s.source,s.dedup_key,s.supersedes,s.payload`

// PendingSignals 返回 emitted_at ≥ since、id > afterID 的上线信号中还缺少某些前瞻期结果的记录（按 id 升序，最多 limit 条；
// 被修正替代的旧记录不再评估，待重算的旧结果不受起始时间限制）。调用方按 afterID 翻页取完，避免永远评估不了的旧记录堵住新记录。
func (s *Store) PendingSignals(ctx context.Context, horizons int, since time.Time, afterID int64, limit int) ([]SignalRecord, error) {
	if limit <= 0 {
		limit = 2000
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+signalColumns+` FROM signal_log s
		WHERE s.source=? AND (s.emitted_at>=? OR EXISTS
          (SELECT 1 FROM signal_outcome o WHERE o.signal_id=s.id AND NOT `+currentOutcome+`)) AND s.id>? AND `+signalActive+`
		AND (SELECT COUNT(*) FROM signal_outcome o WHERE o.signal_id=s.id AND `+currentOutcome+`) < ?
		ORDER BY s.id LIMIT ?`, SignalSourceLive, ts(since), afterID, horizons, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SignalRecord
	for rows.Next() {
		rec, err := scanSignal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ActiveSignal 返回某类信号在某交易日、某参数版本下当前有效（未被替代）的最新一条。
func (s *Store) ActiveSignal(ctx context.Context, kind, subject, tradeDate, version string) (SignalRecord, bool, error) {
	rec, err := scanSignal(s.db.QueryRowContext(ctx, `SELECT `+signalColumns+` FROM signal_log s
		WHERE s.source=? AND s.kind=? AND s.subject=? AND s.trade_date=? AND s.params_version=? AND `+signalActive+`
		ORDER BY s.id DESC LIMIT 1`, SignalSourceLive, kind, subject, tradeDate, version))
	if errors.Is(err, sql.ErrNoRows) {
		return SignalRecord{}, false, nil
	}
	return rec, err == nil, err
}

// EvaluatedHorizons 返回各信号已有结果的前瞻期集合。
func (s *Store) EvaluatedHorizons(ctx context.Context, ids []int64) (map[int64]map[int]bool, error) {
	out := map[int64]map[int]bool{}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(len(ids), start+500)]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.readDB.QueryContext(ctx, `SELECT o.signal_id, o.horizon FROM signal_outcome o JOIN signal_log s ON s.id=o.signal_id WHERE `+currentOutcome+` AND o.signal_id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var h int
			if err := rows.Scan(&id, &h); err != nil {
				rows.Close()
				return nil, err
			}
			if out[id] == nil {
				out[id] = map[int]bool{}
			}
			out[id][h] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// 乘数登记生效日，原价登记“收盘日/下次收盘日”（左闭右开）。空代码是全收益的单日订正。
type outcomeChanges map[string][]string

func invalidateSignalOutcomes(ctx context.Context, tx *sql.Tx, corrections []string) error {
	if len(corrections) == 0 {
		return nil
	}
	if slices.Contains(corrections, "rebuild") {
		_, err := tx.ExecContext(ctx, "UPDATE signal_outcome SET market_codes=''")
		return err
	}
	// 所有登记共用一份临时索引。按战绩查更正日期，避免每个证券重扫一遍战绩。
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE outcome_changes(code TEXT, d TEXT, until_d TEXT, PRIMARY KEY(code,d,until_d)) WITHOUT ROWID`); err != nil {
		return err
	}
	for _, raw := range corrections {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outcome_changes
			SELECT c.key,substr(d.value,1,10),substr(d.value,-10)
			FROM json_each(?) c CROSS JOIN json_each(c.value) d`, raw); err != nil {
			return err
		}
	}
	// 全收益只取首尾。收盘价影响整个区间的净值与回撤，单改入场日乘数则会在比值中约掉。
	// 老记录还没有证券名单，按原信号的标的、持仓和标的池核对。
	const benchmark = `(s.kind='screener' OR (s.kind='strategy' AND json_extract(s.payload,'$.kind')='multifactor'))
		AND EXISTS (SELECT 1 FROM outcome_changes c WHERE c.code='' AND c.d IN (o.entry_date,o.exit_date))`
	const hit = ` AND c.d<=o.exit_date AND c.until_d>o.entry_date`
	const stock = `EXISTS (SELECT 1 FROM outcome_changes WHERE code>'') AND (
		(o.market_codes IS NULL AND EXISTS (SELECT 1 FROM outcome_changes c WHERE c.code=s.subject` + hit + `))
		OR EXISTS (SELECT 1 FROM json_tree(COALESCE(NULLIF(o.market_codes,''),s.payload)) j CROSS JOIN outcome_changes c
			WHERE c.code=j.atom` + hit + `
			AND (o.market_codes IS NOT NULL OR j.path IN ('$.codes','$.pool') OR (j.path LIKE '$.targets[%]' AND lower(j.key)='code'))))`
	if _, err := tx.ExecContext(ctx, `UPDATE signal_outcome AS o SET market_codes='' FROM signal_log AS s
		WHERE o.signal_id=s.id AND o.market_codes IS NOT ''
		AND o.exit_date >= (SELECT MIN(d) FROM outcome_changes)
		AND o.entry_date <= (SELECT MAX(until_d) FROM outcome_changes)
		AND ((`+benchmark+`) OR (`+stock+`))`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DROP TABLE temp.outcome_changes`)
	return err
}

// SaveSignalOutcomes 写入（或按重算结果覆盖）前瞻表现。
func (s *Store) SaveSignalOutcomes(ctx context.Context, items []SignalOutcome, now time.Time, version ...string) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 在写入事务内核对取数前的版本，不能让更正前算出的收益覆盖待重算状态。
	if len(version) > 0 {
		current, err := s.readScreenerVersion(ctx, tx, screenerDataVersionKey)
		if err != nil {
			return err
		}
		if current == "" || current != version[0] {
			return ErrMarketChanging
		}
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO signal_outcome(signal_id,horizon,entry_date,exit_date,ret,excess,hit,max_dd,evaluated_at,equal_estimate,tr_ready,market_codes)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(signal_id,horizon) DO UPDATE SET entry_date=excluded.entry_date, exit_date=excluded.exit_date,
		ret=excluded.ret, excess=excluded.excess, hit=excluded.hit, max_dd=excluded.max_dd, evaluated_at=excluded.evaluated_at, equal_estimate=excluded.equal_estimate,tr_ready=excluded.tr_ready,market_codes=excluded.market_codes`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, o := range items {
		var excess, hit, codes any
		if o.MarketCodes != nil {
			b, _ := json.Marshal(o.MarketCodes)
			codes = string(b)
		}
		if o.Excess != nil {
			excess = nf(*o.Excess)
		}
		if o.Hit != nil {
			hit = 0
			if *o.Hit {
				hit = 1
			}
		}
		if _, err := stmt.ExecContext(ctx, o.SignalID, o.Horizon, o.EntryDate, o.ExitDate, nf(o.Ret), excess, hit, nf(o.MaxDD), ts(now), o.EqualEstimate, !o.MissingTotalReturn, codes); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SignalStats 是某类信号在某个前瞻期的上线战绩汇总（只统计 source=live、未被修正替代的记录）。
type SignalStats struct {
	Recomputing, MissingTotalReturn int
	Estimated                       int      // 本期限内按等权估算的到期样本数
	Count                           int      // 已累计的信号次数（含尚未到期的）
	Since                           string   // 最早一条的交易日；没有记录时为空
	N                               int      // 该前瞻期已到期、已评估的次数
	EntryDays                       int      // 上述结果覆盖的不同入场日数，同日多条仍按原次数计算收益
	AvgRet                          *float64 // 平均收益
	ExcessN                         int      // 参与平均超额的次数（含真实零值）
	AvgExcess                       *float64 // 平均超额（只统计有超额的信号）
	HitRate                         *float64 // 方向命中率（只统计有方向的信号）
	HitN                            int      // 参与命中率统计的次数
	Hits                            int      // 其中方向命中的次数
	MaxDD                           *float64 // 平均期间最大回撤
}

// SignalStats 汇总上线战绩。subject 为空表示该类别全部标的；version 非空时只统计该参数版本发出的信号。
func (s *Store) SignalStats(ctx context.Context, kind, subject, version string, horizon int) (SignalStats, error) {
	return s.SignalStatsFiltered(ctx, kind, subject, version, horizon, SignalFilter{})
}

// RecentSignals 返回某类信号最近的记录（倒序）。
func (s *Store) RecentSignals(ctx context.Context, kind, subject string, limit int) ([]SignalRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+signalColumns+` FROM signal_log s
		WHERE s.kind=? AND (?='' OR s.subject=?) AND `+signalActive+` ORDER BY s.id DESC LIMIT ?`, kind, subject, subject, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SignalRecord{}
	for rows.Next() {
		rec, err := scanSignal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
