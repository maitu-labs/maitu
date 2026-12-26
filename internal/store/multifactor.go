package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

// P9-C4 多因子截面回测的本地数据读取与方案存储。
// 截面按决策日点时计算（只取 d ≤ 决策日的行情、published_at < 决策日的财报、除权日 ≤ 决策日的分红）。
// 只取一天时在库里按窗口聚合；回测报过多期名单（Plan）时按证券分批读一段区间、在内存里逐期算，见 multifactor_panel.go。
// 两条路都不把全市场日线一次装进内存。

// MultiFactorSource 实现 backtest.MultiFactorData。
type MultiFactorSource struct {
	s       *Store
	fromD   int
	toD     int
	once    sync.Once
	err     error
	version string            // init 读数据之前的历史版本：分红、财报读进来就一直用，逐期结果按它存取
	meta    map[string]mfMeta // 股票（含已退市）→ 简称、行业
	primary map[string]Board  // 股票 → 当前通达信主行业（选股筛选的行业条件与行业内分位用）
	action  *CorpActions
	saved   []screen.Filter // 逐期筛选结果要落库的条件（SaveScreens），空表示不落库

	// 多期共用的取数（multifactor_panel.go）
	panelMu sync.Mutex
	plan    []int               // 回测报来的决策日（升序）；空表示逐日单独取
	block   map[int][]crossRow  // 当前这一块决策日的截面
	exp     map[float64]float64 // DuckDB 算过的 exp
	funds   map[string][]fundRow
	// 计划里的决策日按筛选条件选出的代码（screenPlanned），一次算完、逐期取用
	screened map[screenStep][]string
}

// screenStep 是一个决策日和一组筛选条件（screenStepKey）。
type screenStep struct{ date, filter string }

type mfMeta struct {
	name, industry string
}

// MultiFactorSource 返回覆盖 [from, to] 的点时数据源。
func (s *Store) MultiFactorSource(from, to string) *MultiFactorSource {
	if to == "" {
		to = time.Now().Format(time.DateOnly)
	}
	return &MultiFactorSource{s: s, fromD: dateInt(from), toD: dateInt(to)}
}

func (m *MultiFactorSource) init(ctx context.Context) error {
	m.once.Do(func() {
		if m.version, m.err = m.s.screenerHistoryVersion(ctx); m.err != nil {
			return
		}
		m.meta = map[string]mfMeta{}
		rows, err := m.s.db.QueryContext(ctx, `SELECT l.code, COALESCE(n.name, '') FROM stock_list l
			LEFT JOIN security_name n ON n.code=l.code WHERE l.kind='stock'`)
		if err != nil {
			m.err = err
			return
		}
		for rows.Next() {
			var code, name string
			if err := rows.Scan(&code, &name); err != nil {
				rows.Close()
				m.err = err
				return
			}
			m.meta[code] = mfMeta{name: name}
		}
		rows.Close()
		if m.err = rows.Err(); m.err != nil {
			return
		}
		industries, err := m.s.AllPrimaryIndustries(ctx)
		if err != nil {
			m.err = err
			return
		}
		m.primary = industries
		for code, b := range industries {
			if meta, ok := m.meta[code]; ok {
				meta.industry = b.Name
				m.meta[code] = meta
			}
		}
		from := m.fromD
		if t, err := time.Parse(time.DateOnly, intDate(m.fromD)); err == nil {
			from = dateInt(t.AddDate(-1, 0, -10).Format(time.DateOnly))
		}
		m.action, m.err = m.s.loadCorpActions(ctx, from, m.toD)
	})
	return m.err
}

// CrossSection 返回决策日 date 的全市场股票点时截面。
func (m *MultiFactorSource) CrossSection(ctx context.Context, date string) ([]backtest.MFStock, error) {
	if err := m.init(ctx); err != nil {
		return nil, err
	}
	at, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, err
	}
	d := dateInt(date)
	// 回测报过多期名单时：财报整张表只读一次，名单里的决策日一块一块地共用一遍日线和估值（multifactor_panel.go）
	fundamental, err := m.fundamentalLookup(ctx, date)
	if err != nil {
		return nil, err
	}
	rows, planned, err := m.plannedRows(ctx, d)
	if err != nil {
		return nil, err
	}
	if !planned {
		if duckDialect() {
			rows, err = m.s.crossRowsSQL(ctx, at)
		} else {
			rows, err = m.s.sqliteScan().crossSection(ctx, slices.Sorted(maps.Keys(m.meta)), at)
		}
		if err != nil {
			return nil, err
		}
	}
	out := []backtest.MFStock{}
	for _, r := range rows {
		code, closeV := r.code, r.close
		meta, ok := m.meta[code]
		if !ok {
			continue // 只保留股票（剔除场内基金与未登记代码）
		}
		st := backtest.MFStock{Code: code, Name: meta.name, Industry: meta.industry, Traded: r.lastD == d, Close: closeV, AvgAmount: r.amount.Float64}
		if r.p20.Valid && r.p20.Float64 > 0 {
			st.Ret20 = new(r.p0/r.p20.Float64 - 1)
		}
		if r.p60.Valid && r.p60.Float64 > 0 {
			st.Ret60 = new(r.p0/r.p60.Float64 - 1)
		}
		if r.var20.Valid && r.n20 >= 15 {
			st.Vol20 = new(math.Sqrt(max(0, r.var20.Float64)*242) * 100)
		}
		if r.pe.Valid {
			st.PE = new(r.pe.Float64)
		}
		if r.pb.Valid {
			st.PB = new(r.pb.Float64)
		}
		if f, ok := fundamental(code); ok {
			st.ROE, st.DebtRatio, st.ProfitYoY, st.DivYield = f.ROE, f.DebtRatio, f.ProfitYoY, f.DivYieldTTM
		}
		if closeV > 0 {
			// 与选股器一致：近 12 个月现金分红按送转折算到当日股本口径
			if cash := m.action.CashTTM(code, date); cash > 0 {
				st.DivYield = new(cash / closeV * 100)
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// fundamentalLookup 返回取 date 当日可用财报的函数。有多期名单时用读进内存的整张表，否则当场查这一天。
func (m *MultiFactorSource) fundamentalLookup(ctx context.Context, date string) (func(code string) (ds.Fundamental, bool), error) {
	if !m.planned() {
		at, err := m.s.fundamentalsAt(ctx, date)
		if err != nil {
			return nil, err
		}
		return func(code string) (ds.Fundamental, bool) { f, ok := at[code]; return f, ok }, nil
	}
	funds, err := m.fundamentalTable(ctx)
	if err != nil {
		return nil, err
	}
	return func(code string) (ds.Fundamental, bool) { return fundamentalAt(code, funds[code], date) }, nil
}

// fundamentalTable 返回读进内存的整张财报表（只读一次）。
func (m *MultiFactorSource) fundamentalTable(ctx context.Context) (map[string][]fundRow, error) {
	m.panelMu.Lock()
	defer m.panelMu.Unlock()
	if m.funds == nil {
		funds, err := m.s.fundamentalHistory(ctx)
		if err != nil {
			return nil, err
		}
		m.funds = funds
	}
	return m.funds, nil
}

// crossRow 是一只证券在决策日的行情与估值（p20 / p60 是 20 / 60 个交易日前的复权价）。
type crossRow struct {
	code                            string
	lastD, n20                      int
	close, p0                       float64
	p20, p60, var20, pe, pb, amount sql.NullFloat64
}

// crossRowsSQL 用一条查询取全市场截面（DuckDB 版的取法；测试里也用来核对逐只取数的结果）。
func (s *Store) crossRowsSQL(ctx context.Context, at time.Time) ([]crossRow, error) {
	d := dateInt(at.Format(time.DateOnly))
	winStart := dateInt(at.AddDate(0, 0, -130).Format(time.DateOnly)) // 约 85 个交易日，覆盖 60 日动量
	// 估值取决策日及以前 30 个自然日内最新一条（扩展数据常比日线晚一天入库），成交额取同一窗口（约 20 个交易日）均值
	amtStart := dateInt(at.AddDate(0, 0, -30).Format(time.DateOnly))
	rows, err := s.duckRead.QueryContext(ctx, `
		WITH w AS (
			SELECT code, d, close,
			       close * exp(SUM(ln(CASE WHEN mult > 0 THEN mult ELSE 1 END)) OVER (PARTITION BY code ORDER BY d ROWS UNBOUNDED PRECEDING)) AS adj,
			       ROW_NUMBER() OVER (PARTITION BY code ORDER BY d DESC) AS rn
			FROM stock_bar WHERE d > ? AND d <= ? AND close > 0
		), r AS (
			SELECT code, d, close, adj, rn, adj / LAG(adj) OVER (PARTITION BY code ORDER BY d) - 1 AS ret FROM w
		), px AS (
			SELECT code,
			       MAX(d) FILTER (WHERE rn = 1) AS last_d,
			       MAX(close) FILTER (WHERE rn = 1) AS close,
			       MAX(adj) FILTER (WHERE rn = 1) AS p0,
			       MAX(adj) FILTER (WHERE rn = 21) AS p20,
			       MAX(adj) FILTER (WHERE rn = 61) AS p60,
			       `+sqlVarPopFilter("ret", "rn <= 20")+` AS var20,
			       COUNT(ret) FILTER (WHERE rn <= 20) AS n20
			FROM r GROUP BY code
		), ext_ranked AS (
			-- 等价于 ARG_MAX(x, d) FILTER (WHERE x IS NOT NULL)：(code, d) 唯一，非空分区内 d 最大的一行 rn=1
			SELECT code, pe_ttm, pb, amount,
			       ROW_NUMBER() OVER (PARTITION BY code, pe_ttm IS NULL ORDER BY d DESC) AS pe_rn,
			       ROW_NUMBER() OVER (PARTITION BY code, pb IS NULL ORDER BY d DESC) AS pb_rn
			FROM stock_daily_ext WHERE d > ? AND d <= ?
		), ext AS (
			SELECT code,
			       MAX(pe_ttm) FILTER (WHERE pe_ttm IS NOT NULL AND pe_rn = 1) AS pe,
			       MAX(pb) FILTER (WHERE pb IS NOT NULL AND pb_rn = 1) AS pb,
			       AVG(amount) FILTER (WHERE amount > 0) AS avg_amount
			FROM ext_ranked GROUP BY code
		)
		SELECT px.code, px.last_d, px.close, px.p0, px.p20, px.p60, px.var20, px.n20, ext.pe, ext.pb, ext.avg_amount
		FROM px LEFT JOIN ext ON ext.code = px.code`, winStart, d, amtStart, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []crossRow
	for rows.Next() {
		var r crossRow
		if err := rows.Scan(&r.code, &r.lastD, &r.close, &r.p0, &r.p20, &r.p60, &r.var20, &r.n20, &r.pe, &r.pb, &r.amount); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ScreenCodes 在决策日 date 的选股截面上应用筛选条件，返回通过的股票代码（实现 backtest.MultiFactorScreener）。
// 截面与选股页「历史截面 = date」同一构建（行情 d ≤ date、财报 published_at < date、估值分位窗口止于 date），
// 过滤与选股页同一份 ScreenerMatcher；行业 / 板块成分与自选清单只有当前值。
func (m *MultiFactorSource) ScreenCodes(ctx context.Context, date string, f screen.Filter) (map[string]bool, error) {
	codes, err := m.screenCodes(ctx, date, f)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(codes))
	for _, code := range codes {
		out[code] = true
	}
	return out, nil
}

func (m *MultiFactorSource) screenCodes(ctx context.Context, date string, f screen.Filter) ([]string, error) {
	// 空日期会让 BuildScreenerSnapshotAt 返回最新快照（含未来数据），必须拒绝
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, errors.New("选股筛选的决策日无效")
	}
	if err := m.init(ctx); err != nil {
		return nil, err
	}
	f.Kind = "stock"
	key, err := screenStepKey(f)
	if err != nil {
		return nil, err
	}
	m.panelMu.Lock()
	codes, ok := m.screened[screenStep{date, key}]
	m.panelMu.Unlock()
	if ok {
		return codes, nil
	}
	if codes, ok, err := m.savedScreen(ctx, date, f); ok || err != nil {
		return codes, err
	}
	out, err := m.screenPlanned(ctx, date, []screen.Filter{f}, []string{key})
	return out[screenStep{date, key}], err
}

// Bars 返回指定股票在 [from, to] 的不复权日线与除权乘数。
func (m *MultiFactorSource) Bars(ctx context.Context, codes []string, from, to string) (map[string][]backtest.MFBar, error) {
	out := map[string][]backtest.MFBar{}
	if len(codes) == 0 {
		return out, nil
	}
	args := []any{dateInt(from), dateInt(to)}
	for _, c := range codes {
		args = append(args, c)
	}
	rows, err := m.s.duckRead.QueryContext(ctx, `SELECT code, d, close, mult FROM stock_bar WHERE d >= ? AND d <= ? AND code IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(codes)), ",")+`) ORDER BY code, d`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var d int
		var b backtest.MFBar
		if err := rows.Scan(&code, &d, &b.Close, &b.Mult); err != nil {
			return nil, err
		}
		b.Date = intDate(d)
		out[code] = append(out[code], b)
	}
	return out, rows.Err()
}

// Delistings 返回已退市股票的最后交易日。
func (m *MultiFactorSource) Delistings(ctx context.Context) (map[string]string, error) {
	rows, err := m.s.db.QueryContext(ctx, `SELECT code, COALESCE(last_date, 0) FROM stock_list WHERE kind='stock' AND delisted=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	var unknown []any
	for rows.Next() {
		var code string
		var last int
		if err := rows.Scan(&code, &last); err != nil {
			return nil, err
		}
		if last > 0 {
			out[code] = intDate(last)
		} else {
			unknown = append(unknown, code)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(unknown) == 0 {
		return out, nil
	}
	// 退市股票未记录最后交易日时，以本地日线的最后一天为准
	bars, err := m.s.duckRead.QueryContext(ctx, `SELECT code, MAX(d) FROM stock_bar WHERE code IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(unknown)), ",")+`) GROUP BY code`, unknown...)
	if err != nil {
		return nil, err
	}
	defer bars.Close()
	for bars.Next() {
		var code string
		var last int
		if err := bars.Scan(&code, &last); err != nil {
			return nil, err
		}
		out[code] = intDate(last)
	}
	return out, bars.Err()
}

// MultiFactorStrategy 是保存的多因子方案。
type MultiFactorStrategy struct {
	ID        int64                    `json:"id"`
	Name      string                   `json:"name"`
	Spec      backtest.MultiFactorSpec `json:"spec"`
	CreatedAt string                   `json:"createdAt"`
	UpdatedAt string                   `json:"updatedAt"`
}

func (s *Store) migrateMultiFactor() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS multifactor_strategy (
		id INTEGER PRIMARY KEY, name TEXT NOT NULL, spec_json TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	if err != nil {
		return err
	}
	return s.migrateMultiFactorRegistry() // v6-W2：加列 source、origin_json（见 strategy.go）
}

// MultiFactorStrategies 返回全部多因子方案（按 ID 倒序）。
func (s *Store) MultiFactorStrategies(ctx context.Context) ([]MultiFactorStrategy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, spec_json, created_at, updated_at FROM multifactor_strategy ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MultiFactorStrategy{}
	for rows.Next() {
		item, err := scanMultiFactor(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// MultiFactorStrategy 读取一个方案；不存在返回 sql.ErrNoRows。
func (s *Store) MultiFactorStrategy(ctx context.Context, id int64) (MultiFactorStrategy, error) {
	return scanMultiFactor(s.db.QueryRowContext(ctx, `SELECT id, name, spec_json, created_at, updated_at FROM multifactor_strategy WHERE id=?`, id))
}

func scanMultiFactor(r scanner) (MultiFactorStrategy, error) {
	var item MultiFactorStrategy
	var js string
	if err := r.Scan(&item.ID, &item.Name, &js, &item.CreatedAt, &item.UpdatedAt); err != nil {
		return item, err
	}
	return item, json.Unmarshal([]byte(js), &item.Spec)
}

// SaveMultiFactorStrategy 新建（ID 为 0）或更新方案；方案须已通过 Validate。
func (s *Store) SaveMultiFactorStrategy(ctx context.Context, item MultiFactorStrategy, now time.Time) (MultiFactorStrategy, error) {
	item.Name = strings.TrimSpace(item.Name)
	if item.Name == "" || len([]rune(item.Name)) > 40 {
		return item, errors.New("方案名称须为 1–40 个字符")
	}
	js, err := json.Marshal(item.Spec)
	if err != nil {
		return item, err
	}
	if item.ID == 0 {
		r, err := s.db.ExecContext(ctx, `INSERT INTO multifactor_strategy(name, spec_json, created_at, updated_at) VALUES(?,?,?,?)`, item.Name, string(js), ts(now), ts(now))
		if err != nil {
			return item, err
		}
		if item.ID, err = r.LastInsertId(); err != nil {
			return item, err
		}
		return s.MultiFactorStrategy(ctx, item.ID)
	}
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	r, err := s.db.ExecContext(ctx, `UPDATE multifactor_strategy SET name=?, spec_json=?, updated_at=? WHERE id=?`, item.Name, string(js), ts(now), item.ID)
	if err != nil {
		return item, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return item, sql.ErrNoRows
	}
	return s.MultiFactorStrategy(ctx, item.ID)
}

// DeleteMultiFactorStrategy 删除方案。方案还在模拟盘里管着东西时返回 *StrategyInUseError，不删除：
// 方案 id 会复用，删掉后新方案拿到同一个 id 会把旧方案名下的持仓认成自己的（v6-W2）。
func (s *Store) DeleteMultiFactorStrategy(ctx context.Context, id int64) error {
	unlock := s.LockSimOrders()
	defer unlock()
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM multifactor_strategy WHERE id=?`, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	if err := s.StrategyInUse(ctx, StrategyKeyMF+strconv.FormatInt(id, 10), 0); err != nil {
		return err
	}
	r, err := s.db.ExecContext(ctx, `DELETE FROM multifactor_strategy WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
