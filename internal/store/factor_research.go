package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type FactorResearch struct {
	AsOf    string `json:"asOf"`
	From    string `json:"from"`
	To      string `json:"to"`
	Samples int    `json:"samples"`
	// Stocks 是单月横截面（有下月收益）的最大股票数；EligibleMonths 是横截面达到最低样本的月份数。
	Stocks         int `json:"stocks"`
	EligibleMonths int `json:"eligibleMonths"`
	// 样本不足时 Sufficient=false、Factors 为空数组：不返回全零的因子统计（方案 11.4）。
	Sufficiency
	Factors []FactorResearchFactor `json:"factors"`
}

// FactorResearchFactor 是单个因子的月度统计。HitRate 是月度 Rank IC 为正的月份占比（因子按预期方向生效的比例），用于“持续性”结论。
type FactorResearchFactor struct {
	Key         string    `json:"key"`
	Label       string    `json:"label"`
	Months      int       `json:"months"`
	RankIC      float64   `json:"rankIc"`
	IR          float64   `json:"ir"`
	HitRate     float64   `json:"hitRate"`
	Turnover    float64   `json:"turnover"`
	Quintiles   []float64 `json:"quintiles"`
	Decay       []float64 `json:"decay"`
	SampleCount int       `json:"sampleCount"`
}

// factorResearchRow 是单只股票在某个月末的因子取值与复权未来收益（returns[m] 为第 (m+1)*20 个交易日的收益率）。
type factorResearchRow struct {
	date, code string
	close      float64
	values     [7]sql.NullFloat64
	returns    [12]sql.NullFloat64
}

// factorResearchSpecs 定义各因子的多头方向：lowerBetter 为 true 时值越小越优（排序前取负），
// 保证 Rank IC 为正即代表因子按预期方向有效、Q5 恒为多头组。
var factorResearchSpecs = []struct {
	key, label  string
	lowerBetter bool
	positive    bool // 只保留正值（PE/PB 亏损或无效值剔除）
}{
	{"value", "价值", true, true},
	{"pb", "PB", true, true},
	{"quality", "质量", false, false},
	{"dividend", "红利", false, false},
	{"growth", "成长", false, false},
	{"lowVol", "低波", true, false},
	{"momentum", "动量", false, false},
}

// v5：结果带 sufficient / stocks / eligibleMonths；v6：因子带 hitRate。旧版本缓存缺这些字段，必须失效。
const factorResearchCacheVersion = "v6"

// FactorResearchMonthly computes monthly cross-sectional Rank IC and quintile portfolios.
// 价格类因子与未来收益均使用 stock_bar.mult 链式复权价；样本仅含 stock_list.kind='stock' 的个股；
// 财报按 published_at < 观察日 选择最新报告期（点时纪律）。
func (s *Store) FactorResearchMonthly(ctx context.Context, from, to string) (FactorResearch, error) {
	q, err := s.factorResearchQuery(ctx, from, to)
	if err != nil {
		return FactorResearch{}, err
	}
	if out, ok := s.factorResearchCacheHit(ctx, q); ok {
		return out, nil
	}
	// 全市场更早的历史还没补完：本地只有一年多的日线，算出来的 Rank IC 只有十几个月。不算、也不落缓存。
	if pending, shallow, n, err := s.HistoryPending(ctx); err == nil && pending {
		return FactorResearch{AsOf: q.asOf, From: q.from, To: q.to, Sufficiency: Lacking("%s", HistoryPendingReason(shallow, n)), Factors: []FactorResearchFactor{}}, nil
	}
	rows, err := s.loadFactorResearchRows(ctx, q.from, q.to)
	if err != nil {
		return FactorResearch{}, err
	}
	out := gateFactorResearch(aggregateFactorResearch(q.from, q.to, rows))
	out.AsOf = q.asOf
	if encoded, err := json.Marshal(out); err == nil {
		s.saveFactorResearch(ctx, q, string(encoded))
	}
	return out, nil
}

// 落盘失败时只保留最近一次结果。使用同一版本键，轮询也能拿到刚完成的计算。
type factorResearchFallback struct{ key, payload string }

// factorResearchSaveTimeout 是落结果的时间上限。
const factorResearchSaveTimeout = 10 * time.Second

// saveFactorResearch 落下算好的结果。这时才取消（给用户的计算让路、停机）也写完：算了几十秒到几分钟，不能白算。
// 写不进去不影响这次返回，最近一份结果留在内存。
func (s *Store) saveFactorResearch(ctx context.Context, q factorResearchQueryKey, payload string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), factorResearchSaveTimeout)
	defer cancel()
	if err := s.saveFactorResearchCache(ctx, q.version, q.key, payload); err != nil {
		s.factorFallback.Store(&factorResearchFallback{q.key, payload})
		log.Printf("store: 因子研究结果没有写进缓存，暂存于内存：%v", err)
	}
	lastCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), factorResearchSaveTimeout)
	defer finish()
	if err := s.saveFactorResearchLast(lastCtx, q.rangeKey, q.asOf, payload); err != nil {
		log.Printf("store: 因子研究的上次结果没有保存：%v", err)
	}
}

// FactorResearchCached 只查缓存、不计算：当前数据版本已经算过这段区间时返回结果和 true（v7-W5）。
func (s *Store) FactorResearchCached(ctx context.Context, from, to string) (FactorResearch, bool, error) {
	q, err := s.factorResearchQuery(ctx, from, to)
	if err != nil {
		return FactorResearch{}, false, err
	}
	out, ok := s.factorResearchCacheHit(ctx, q)
	return out, ok, nil
}

// factorResearchQueryKey 是一次因子研究请求归一后的区间、数据日期与缓存键。
type factorResearchQueryKey struct {
	from, to, asOf     string
	version, key       string
	rangeKey           string // mt.db 里“上次结果”的键：区间起点 + 终点（没指定终点时为 latest）
	explicitTo, hasBar bool
}

// factorResearchQuery 归一请求区间。没指定终点时按本地日线最新一天算（v7-W5：原来按当天日期，缓存键每个自然日都变，
// 周末、节假日、盘中再进页都要重算 1–2 分钟），数据日期就是这一天。
func (s *Store) factorResearchQuery(ctx context.Context, from, to string) (factorResearchQueryKey, error) {
	q := factorResearchQueryKey{from: from, to: to, explicitTo: to != ""}
	if q.from == "" {
		q.from = "2015-01-01"
	}
	maxBar, version, err := s.factorResearchDataVersion(ctx)
	if err != nil {
		return q, err
	}
	q.version = version
	q.asOf = time.Now().Format(time.DateOnly)
	if maxBar > 0 {
		q.asOf, q.hasBar = intDate(int(maxBar)), true
	}
	if to != "" { // 指定的终点晚于全市场日线够数的那一天时，月末截面同样只算到那一天
		if d, err := s.marketCutoff(ctx, dateInt(to)); err != nil {
			return q, err
		} else if d < dateInt(to) {
			q.to = intDate(d)
		}
	}
	if q.to == "" {
		q.to = q.asOf
	} else if q.to < q.asOf {
		q.asOf = q.to
	}
	q.key = version + "|" + q.from + "|" + q.to
	q.rangeKey = q.from + "|latest"
	if q.explicitTo {
		q.rangeKey = q.from + "|" + to
	}
	return q, nil
}

func (s *Store) factorResearchCacheHit(ctx context.Context, q factorResearchQueryKey) (FactorResearch, bool) {
	// 表还没建时查询报错，按没有缓存处理；不在这里建表：建表要抢写锁，同步写库时页面会跟着等。
	var cached string
	if recent := s.factorFallback.Load(); recent != nil && recent.key == q.key {
		cached = recent.payload
	} else if err := s.duckRead.QueryRowContext(ctx, `SELECT payload FROM factor_research_cache WHERE cache_key=?`, q.key).Scan(&cached); err != nil {
		return FactorResearch{}, false
	}
	var out FactorResearch
	if json.Unmarshal([]byte(cached), &out) != nil {
		return FactorResearch{}, false
	}
	if out.AsOf == "" {
		out.AsOf = q.asOf
	}
	return out, true
}

// factorResearchDataVersion 由日线、财报、分红的最新日期组成缓存版本，新数据同步后自动失效；同时返回日线最新一天（yyyymmdd，见 marketCutoff）。
func (s *Store) factorResearchDataVersion(ctx context.Context) (int64, string, error) {
	_, last, err := s.barDays(ctx)
	if err == nil {
		last, err = s.marketCutoff(ctx, last)
	}
	if err != nil {
		return 0, "", err
	}
	var maxFund, maxDiv sql.NullString
	if err := s.duckRead.QueryRowContext(ctx, `SELECT (SELECT MAX(published_at) FROM stock_fundamental), (SELECT MAX(ex_date) FROM stock_cash_dividend)`).Scan(&maxFund, &maxDiv); err != nil {
		return 0, "", err
	}
	// 普通版（SQLite）数一遍行数要读完整条索引，磁盘慢时要几十秒；改用数据版本号，每次写入日线、估值或财报都会加 1。
	var count string
	if duckDialect() {
		var bars int64
		if err := s.duckRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_bar`).Scan(&bars); err != nil {
			return 0, "", err
		}
		count = strconv.FormatInt(bars, 10)
	} else if count, err = s.screenerDataVersion(ctx); err != nil {
		return 0, "", err
	}
	return int64(last), fmt.Sprintf("%s|%d.%s|%s|%s", factorResearchCacheVersion, last, count, maxFund.String, maxDiv.String), nil
}

// ---- v7-W5：最近一次结果落在 mt.db，数据更新后进页先显示它，后台算完再换 ----

// FactorResearchLast 是某段区间最近一次算好的结果。
type FactorResearchLast struct {
	Result     FactorResearch
	AsOf       string // 这份结果的数据日期
	ComputedAt string // RFC3339
}

func (s *Store) ensureFactorResearchLast(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS factor_research_last(
		range_key TEXT PRIMARY KEY, as_of TEXT NOT NULL, payload TEXT NOT NULL, computed_at TEXT NOT NULL)`)
	return err
}

func (s *Store) saveFactorResearchLast(ctx context.Context, rangeKey, asOf, payload string) error {
	if err := s.ensureFactorResearchLast(ctx); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO factor_research_last(range_key,as_of,payload,computed_at) VALUES(?,?,?,?)
		ON CONFLICT(range_key) DO UPDATE SET as_of=excluded.as_of, payload=excluded.payload, computed_at=excluded.computed_at`,
		rangeKey, asOf, payload, time.Now().UTC().Format(time.RFC3339))
	return err
}

// FactorResearchLastResult 读这段区间最近一次算好的结果（不管数据版本）；没有时 ok=false。
func (s *Store) FactorResearchLastResult(ctx context.Context, from, to string) (FactorResearchLast, bool, error) {
	if from == "" {
		from = "2015-01-01"
	}
	rangeKey := from + "|latest"
	if to != "" {
		rangeKey = from + "|" + to
	}
	if err := s.ensureFactorResearchLast(ctx); err != nil {
		return FactorResearchLast{}, false, err
	}
	var last FactorResearchLast
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT as_of, payload, computed_at FROM factor_research_last WHERE range_key=?`, rangeKey).
		Scan(&last.AsOf, &payload, &last.ComputedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return FactorResearchLast{}, false, nil
	}
	if err != nil {
		return FactorResearchLast{}, false, err
	}
	if json.Unmarshal([]byte(payload), &last.Result) != nil {
		return FactorResearchLast{}, false, nil
	}
	if last.Result.AsOf == "" {
		last.Result.AsOf = last.AsOf
	}
	return last, true, nil
}

// 缓存可选，整理或同步占用写锁时直接返回计算结果。
func (s *Store) saveFactorResearchCache(ctx context.Context, version, key, payload string) error {
	if !s.duckWriteMu.TryLock() {
		return errors.New("行情库正在写入")
	}
	defer s.duckWriteMu.Unlock()
	if _, err := s.duck.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS factor_research_cache(cache_key VARCHAR PRIMARY KEY, payload VARCHAR, created_at TIMESTAMP)`); err != nil {
		return err
	}
	prefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(version+"|") + "%"
	if _, err := s.duck.ExecContext(ctx, `DELETE FROM factor_research_cache WHERE cache_key NOT LIKE ? ESCAPE '\'`, prefix); err != nil {
		return err
	}
	_, err := s.duck.ExecContext(ctx, `INSERT INTO factor_research_cache(cache_key,payload,created_at) VALUES(?,?,current_timestamp) ON CONFLICT(cache_key) DO UPDATE SET payload=excluded.payload,created_at=excluded.created_at`, key, payload)
	return err
}

// stockCodesOfKind 读取 stock_list 中指定类型的代码集合（SQLite 元数据库）。
func (s *Store) stockCodesOfKind(ctx context.Context, kind string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code FROM stock_list WHERE kind=?`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		out[code] = true
	}
	return out, rows.Err()
}

type factorFundamental struct {
	reportDate, published string
	roe, div, yoy         sql.NullFloat64
}

// loadFactorFundamentals 读取全部财报，按 report_date DESC 排列，便于按观察日挑选最新已发布报告期。
func (s *Store) loadFactorFundamentals(ctx context.Context) (map[string][]factorFundamental, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, report_date, published_at, roe, div_yield_ttm, net_profit_yoy
		FROM stock_fundamental ORDER BY code, report_date DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]factorFundamental{}
	for rows.Next() {
		var code string
		var f factorFundamental
		if err := rows.Scan(&code, &f.reportDate, &f.published, &f.roe, &f.div, &f.yoy); err != nil {
			return nil, err
		}
		if len(f.published) > 10 {
			f.published = f.published[:10]
		}
		out[code] = append(out[code], f)
	}
	return out, rows.Err()
}

// loadFactorResearchRows 计算 [from, to] 内每个月末的个股因子截面与复权未来收益。
func (s *Store) loadFactorResearchRows(ctx context.Context, from, to string) ([]factorResearchRow, error) {
	stocks, err := s.stockCodesOfKind(ctx, "stock")
	if err != nil {
		return nil, err
	}
	fromD, toD := dateInt(from)-10000, dateInt(to)
	codes := slices.Sorted(maps.Keys(stocks))
	var all []factorResearchRow
	if duckDialect() {
		all, err = s.factorRowsSQL(ctx, codes, fromD, toD)
	} else {
		all, err = s.sqliteScan().factorRows(ctx, codes, fromD, toD)
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].date < all[j].date })

	funds, err := s.loadFactorFundamentals(ctx)
	if err != nil {
		return nil, err
	}
	actions, err := s.loadCorpActions(ctx, fromD-10000, toD)
	if err != nil {
		return nil, err
	}
	for i := range all {
		r := &all[i]
		day := intDate(dateInt(r.date))
		// 同日多份公告（如年报与一季报同日发布）只取已发布的最新报告期，保证单标的单月末仅一行。
		for _, f := range funds[r.code] {
			if f.published < day {
				r.values[2], r.values[3], r.values[4] = f.roe, f.div, f.yoy
				break
			}
		}
		if !r.values[3].Valid && r.close > 0 {
			if cash := actions.CashTTM(r.code, day); cash > 0 {
				r.values[3] = sql.NullFloat64{Float64: 100 * cash / r.close, Valid: true}
			}
		}
	}
	return all, nil
}

// factorRowsSQL 用窗口查询分批计算（DuckDB 版的取法；测试里也用来核对逐只取数的结果）。
func (s *Store) factorRowsSQL(ctx context.Context, codes []string, fromD, toD int) ([]factorResearchRow, error) {
	// 月末取全部证券在当月最后一个有收盘价的交易日（与原先一次性计算同口径），先单独算出来；
	// 窗口计算按股票分批：窗口都按代码分区，分批结果与一次性计算相同，但内存只要几分之一
	// （全市场 11 年一次性计算在限 4GB 的容器里超过 DuckDB 内存上限，2026-12-11 实测）。
	monthEnds, err := s.factorMonthEndsSQL(ctx, fromD, toD)
	if err != nil {
		return nil, err
	}
	if len(monthEnds) == 0 {
		return nil, nil
	}
	monthArgs := make([]any, len(monthEnds))
	for i, d := range monthEnds {
		monthArgs[i] = d
	}
	var all []factorResearchRow
	for batch := range slices.Chunk(codes, factorResearchBatch) {
		codeArgs := make([]any, len(batch))
		for i, c := range batch {
			codeArgs[i] = c
		}
		query := `WITH base AS (
		SELECT code, d, close,
			close * EXP(SUM(CASE WHEN mult>0 AND ` + sqlIsFinite("mult") + ` THEN LN(mult) ELSE 0 END)
				OVER (PARTITION BY code ORDER BY d ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)) adj
		FROM stock_bar WHERE d BETWEEN ? AND ? AND close>0 AND ` + sqlIsFinite("close") + ` AND code IN (` + placeholders(len(batch)) + `)
	), daily0 AS (
		SELECT code,d,close,adj,
			LAG(adj,20) OVER w mom20,
			LAG(adj,60) OVER w mom60,
			LAG(adj) OVER w prev_adj,
			LEAD(adj,20) OVER w f20, LEAD(adj,40) OVER w f40, LEAD(adj,60) OVER w f60,
			LEAD(adj,80) OVER w f80, LEAD(adj,100) OVER w f100, LEAD(adj,120) OVER w f120,
			LEAD(adj,140) OVER w f140, LEAD(adj,160) OVER w f160, LEAD(adj,180) OVER w f180,
			LEAD(adj,200) OVER w f200, LEAD(adj,220) OVER w f220, LEAD(adj,240) OVER w f240
		FROM base WINDOW w AS (PARTITION BY code ORDER BY d)
	), daily AS (
		SELECT *,
			` + sqlStddevSampOver("CASE WHEN prev_adj>0 THEN adj/prev_adj-1 ELSE NULL END",
			"OVER (PARTITION BY code ORDER BY d ROWS BETWEEN 19 PRECEDING AND CURRENT ROW)") + ` * SQRT(252) low_vol
		FROM daily0
	), m AS (
		SELECT * FROM daily WHERE d IN (` + placeholders(len(monthEnds)) + `)
	)
	SELECT m.code, CAST(m.d AS VARCHAR), m.close, m.adj, e.pe_ttm, e.pb, m.low_vol, m.mom20, m.mom60,
		m.f20,m.f40,m.f60,m.f80,m.f100,m.f120,m.f140,m.f160,m.f180,m.f200,m.f220,m.f240
	FROM m LEFT JOIN stock_daily_ext e ON e.code=m.code AND e.d=m.d`
		args := append(append([]any{fromD, toD}, codeArgs...), monthArgs...)
		rows, err := s.duckRead.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r factorResearchRow
			var adj float64
			var mom20, mom60 sql.NullFloat64
			var fwd [12]sql.NullFloat64
			if err := rows.Scan(&r.code, &r.date, &r.close, &adj, &r.values[0], &r.values[1], &r.values[5], &mom20, &mom60,
				&fwd[0], &fwd[1], &fwd[2], &fwd[3], &fwd[4], &fwd[5], &fwd[6], &fwd[7], &fwd[8], &fwd[9], &fwd[10], &fwd[11]); err != nil {
				rows.Close()
				return nil, err
			}
			if !(adj > 0) {
				continue
			}
			if mom20.Valid && mom60.Valid && mom20.Float64 > 0 && mom60.Float64 > 0 {
				r.values[6] = sql.NullFloat64{Float64: ((adj/mom20.Float64 - 1) + (adj/mom60.Float64 - 1)) / 2, Valid: true}
			}
			for m := range fwd {
				if fwd[m].Valid && fwd[m].Float64 > 0 {
					r.returns[m] = sql.NullFloat64{Float64: fwd[m].Float64/adj - 1, Valid: true}
				}
			}
			all = append(all, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return all, nil
}

// gateFactorResearch 按样本门槛给出 sufficient 标志；样本不足时清空因子统计，不返回全零结构（方案 11.4）。
func gateFactorResearch(out FactorResearch) FactorResearch {
	out.Sufficiency = factorResearchSufficiency(out.Stocks, out.EligibleMonths)
	if !out.Sufficient {
		out.Factors = []FactorResearchFactor{}
	}
	return out
}

// aggregateFactorResearch 按月做横截面 Rank IC、五分位组合（Q5 恒为多头组）与多头组换手统计。
func aggregateFactorResearch(from, to string, all []factorResearchRow) FactorResearch {
	byMonth := map[string][]factorResearchRow{}
	for _, r := range all {
		if len(r.date) >= 6 {
			byMonth[r.date[:6]] = append(byMonth[r.date[:6]], r)
		}
	}
	out := FactorResearch{From: from, To: to, Samples: len(all), Factors: make([]FactorResearchFactor, len(factorResearchSpecs))}
	for i, spec := range factorResearchSpecs {
		out.Factors[i] = FactorResearchFactor{Key: spec.key, Label: spec.label, Quintiles: make([]float64, 5), Decay: make([]float64, 12)}
	}
	months := make([]string, 0, len(byMonth))
	for month := range byMonth {
		months = append(months, month)
	}
	sort.Strings(months)
	for _, month := range months {
		stocks := 0
		for _, row := range byMonth[month] {
			if row.returns[0].Valid {
				stocks++
			}
		}
		out.Stocks = max(out.Stocks, stocks)
		if stocks >= factorResearchMinStocks {
			out.EligibleMonths++
		}
	}
	previousTop := make([]map[string]bool, len(factorResearchSpecs))
	turnoverPeriods := make([]int, len(factorResearchSpecs))
	decayMonths := make([][12]int, len(factorResearchSpecs))
	// 各因子互不影响，分开并行算；每个因子内部仍按月份先后累加，结果与逐月逐因子计算逐位相同。
	var wg sync.WaitGroup
	for fi, spec := range factorResearchSpecs {
		wg.Go(func() {
			for _, month := range months {
				monthRows := byMonth[month]
				items := make([]factorItem, 0, len(monthRows))
				for ri := range monthRows {
					row := &monthRows[ri]
					v := row.values[fi]
					if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
						continue
					}
					if spec.positive && v.Float64 <= 0 {
						continue
					}
					if !row.returns[0].Valid {
						continue
					}
					score := v.Float64
					if spec.lowerBetter {
						score = -score
					}
					items = append(items, factorItem{code: row.code, value: score, returns: &row.returns})
				}
				out.Factors[fi].SampleCount += len(items)
				if len(items) < 10 {
					continue
				}
				slices.SortStableFunc(items, func(a, b factorItem) int { return cmp.Compare(a.value, b.value) })
				ic := rankCorrelation(items)
				out.Factors[fi].RankIC += ic
				out.Factors[fi].IR += ic * ic
				out.Factors[fi].Months++
				if ic > 0 {
					out.Factors[fi].HitRate++
				}
				top := make(map[string]bool)
				for _, item := range items[4*len(items)/5:] {
					top[item.code] = true
				}
				if previousTop[fi] != nil {
					out.Factors[fi].Turnover += turnoverRate(previousTop[fi], top)
					turnoverPeriods[fi]++
				}
				previousTop[fi] = top
				for q := 0; q < 5; q++ {
					lo, hi := q*len(items)/5, (q+1)*len(items)/5
					if hi <= lo {
						continue
					}
					sum := 0.0
					for _, item := range items[lo:hi] {
						sum += item.returns[0].Float64
					}
					out.Factors[fi].Quintiles[q] += sum / float64(hi-lo)
				}
				for m := 0; m < 12; m++ {
					if n := validReturnCount(items, m); n >= 2 {
						out.Factors[fi].Decay[m] += rankCorrelationAt(items, m)
						decayMonths[fi][m]++
					}
				}
			}
		})
	}
	wg.Wait()
	for i := range out.Factors {
		f := &out.Factors[i]
		if f.Months > 0 {
			f.RankIC /= float64(f.Months)
			f.IR = f.RankIC / math.Sqrt(maxFloat(f.IR/float64(f.Months)-f.RankIC*f.RankIC, 1e-12))
			f.HitRate /= float64(f.Months)
			if turnoverPeriods[i] > 0 {
				f.Turnover /= float64(turnoverPeriods[i])
			}
			for q := range f.Quintiles {
				f.Quintiles[q] /= float64(f.Months)
			}
			for m := range f.Decay {
				if decayMonths[i][m] > 0 {
					f.Decay[m] /= float64(decayMonths[i][m])
				}
			}
		}
	}
	return out
}

type factorItem struct {
	code    string
	value   float64
	returns *[12]sql.NullFloat64
}

func rankCorrelation(items []factorItem) float64 {
	return rankCorrelationAt(items, 0)
}

func rankCorrelationAt(items []factorItem, horizon int) float64 {
	if horizon < 0 || horizon >= 12 {
		return 0
	}
	ys := make([]float64, 0, len(items))
	for _, item := range items {
		if r := &item.returns[horizon]; r.Valid {
			ys = append(ys, r.Float64)
		}
	}
	n := len(ys)
	if n < 2 {
		return 0
	}
	sorted := append([]float64(nil), ys...)
	sort.Float64s(sorted)
	sum := 0.0
	for i, y := range ys {
		rank := sort.SearchFloat64s(sorted, y)
		d := float64(i - rank)
		sum += d * d
	}
	return 1 - 6*sum/(float64(n)*(float64(n*n)-1))
}

func validReturnCount(items []factorItem, horizon int) int {
	n := 0
	for _, item := range items {
		if item.returns[horizon].Valid {
			n++
		}
	}
	return n
}

func turnoverRate(previous, current map[string]bool) float64 {
	if len(current) == 0 {
		return 0
	}
	changed := 0
	for code := range previous {
		if !current[code] {
			changed++
		}
	}
	for code := range current {
		if !previous[code] {
			changed++
		}
	}
	return float64(changed) / float64(2*len(current))
}
func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// factorResearchBatch 是因子研究窗口计算每批的股票数。
const factorResearchBatch = 600

// factorMonthEndsSQL 返回 [fromD, toD] 内每个月最后一个有有效收盘价的交易日（全部证券合计）。
func (s *Store) factorMonthEndsSQL(ctx context.Context, fromD, toD int) ([]int, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT MAX(d) FROM stock_bar WHERE d BETWEEN ? AND ? AND close>0 AND `+sqlIsFinite("close")+`
		GROUP BY SUBSTR(CAST(d AS VARCHAR),1,6) ORDER BY 1`, fromD, toD)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
