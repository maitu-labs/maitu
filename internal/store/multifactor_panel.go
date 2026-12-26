package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"maps"
	"math"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
)

// 多因子回测原来每个决策日各查一次全市场：DuckDB 每次都要把约 85 个交易日 × 全市场的行按证券排序开窗口，
// 普通版每次逐只取一遍，财报每次都对整张表排名。相邻两期读的大多是同一批行。
// 回测事先知道全部决策日（Plan）：这里按证券把一段区间的日线和估值只读一遍，在内存里逐个决策日算；财报整张表只读一次。
//
// 每个决策日的算法和单日取数（crossRowsSQL / sqliteScan.crossSections）是同一套：复权价仍从各自窗口的第一天累乘，
// 不能改成全区间只累乘一次，否则 20 / 60 日涨幅和波动率的末位会变。
//
// 内存：一块最多 mfPanelDates 个决策日，结果约 64 × 5,500 只 × 150 字节 ≈ 55MB；DuckDB 一批约 mfPanelRows 行日线，
// 取回来的列表几十 MB，批与批之间复用。区间再长也只是块数变多。财报历史约 23 万行，25MB 左右。实测峰值见 PR 说明。

// mfPanelDates 是一块里最多放几个决策日的截面。
const mfPanelDates = 64

// mfPanelRows 是 DuckDB 一批大约取多少行日线：区间越长，一批的证券越少，取回来的列表占的内存不跟着区间涨。
const mfPanelRows = 300_000

// mfPanelBatch 返回 [from, to]（YYYYMMDD）这段区间一批取多少只证券。
func mfPanelBatch(from, to int) int {
	days := 245 // 一年的交易日数
	if a, err := time.Parse("20060102", strconv.Itoa(from)); err == nil {
		if b, err := time.Parse("20060102", strconv.Itoa(to)); err == nil {
			days = max(1, int(b.Sub(a).Hours()/24)*245/365)
		}
	}
	return min(600, max(50, mfPanelRows/days))
}

// panelBar 是一根 close > 0 的日线。mult 在普通版里是除权乘数，在 DuckDB 版里是库算好的 ln(乘数)。
type panelBar struct {
	d           int
	close, mult float64
}

// panelExt 是一天的估值与成交额。
type panelExt struct {
	d              int
	pe, pb, amount sql.NullFloat64
}

// mfWindow 是一个决策日和它的两个取数窗口（都是左开右闭）。
type mfWindow struct {
	d       int
	barFrom int // 往前 130 个自然日，约 85 个交易日，覆盖 60 日动量
	extFrom int // 往前 30 个自然日：估值取其中最新一条（扩展数据常比日线晚一天入库），成交额取均值
}

func mfWindowOf(at time.Time) mfWindow {
	return mfWindow{d: dateInt(at.Format(time.DateOnly)), barFrom: dateInt(at.AddDate(0, 0, -130).Format(time.DateOnly)),
		extFrom: dateInt(at.AddDate(0, 0, -30).Format(time.DateOnly))}
}

// Plan 告诉数据源回测接下来会取哪些决策日的截面（实现 backtest.MultiFactorPlanner）。
// 不在名单里的日子（例如休市顺延的那一天）照旧单独取，结果相同。
func (m *MultiFactorSource) Plan(dates []string) {
	plan := make([]int, 0, len(dates))
	for _, d := range dates {
		if _, err := time.Parse(time.DateOnly, d); err == nil {
			plan = append(plan, dateInt(d))
		}
	}
	slices.Sort(plan)
	plan = slices.Compact(plan)
	m.panelMu.Lock()
	defer m.panelMu.Unlock()
	m.plan, m.block = nil, nil
	if len(plan) > 1 { // 只取一天时单独取更省
		m.plan = plan
	}
}

// plannedRows 返回名单里的决策日 d 的截面；d 不在名单里时 ok=false。
func (m *MultiFactorSource) plannedRows(ctx context.Context, d int) (rows []crossRow, ok bool, err error) {
	m.panelMu.Lock()
	defer m.panelMu.Unlock()
	i, found := slices.BinarySearch(m.plan, d)
	if !found {
		return nil, false, nil
	}
	if rows, ok := m.block[d]; ok {
		return rows, true, nil
	}
	m.block = nil // 先放掉上一块再算下一块
	dates := m.plan[i:min(i+mfPanelDates, len(m.plan))]
	windows := make([]mfWindow, len(dates))
	for k, day := range dates {
		at, err := time.Parse(time.DateOnly, intDate(day))
		if err != nil {
			return nil, false, err
		}
		windows[k] = mfWindowOf(at)
	}
	codes := slices.Sorted(maps.Keys(m.meta))
	var out [][]crossRow
	if duckDialect() {
		if m.exp == nil {
			m.exp = map[float64]float64{}
		}
		out, err = m.s.crossBlockSQL(ctx, codes, windows, m.exp)
	} else {
		out, err = m.s.sqliteScan().crossSections(ctx, codes, windows)
	}
	if err != nil {
		return nil, false, err
	}
	m.block = make(map[int][]crossRow, len(dates))
	for k, day := range dates {
		m.block[day] = out[k]
	}
	return m.block[d], true, nil
}

// planned 报告有没有多期名单（有就值得把财报整张表读进来）。
func (m *MultiFactorSource) planned() bool {
	m.panelMu.Lock()
	defer m.panelMu.Unlock()
	return len(m.plan) > 0
}

// windowBars 取 bars（按日期升序）里落在决策日窗口内的那一段。
func windowBars(bars []panelBar, w mfWindow) []panelBar {
	lo := sort.Search(len(bars), func(i int) bool { return bars[i].d > w.barFrom })
	hi := sort.Search(len(bars), func(i int) bool { return bars[i].d > w.d })
	return bars[lo:hi]
}

// crossBlockSQL 是 DuckDB 版的多期取数：按证券分批把区间内的日线、估值各读一遍，逐个决策日照 crossRowsSQL 的口径算。
// exp 记着库算过的 exp 值，跨批、跨块复用。
func (s *Store) crossBlockSQL(ctx context.Context, codes []string, windows []mfWindow, exp map[float64]float64) ([][]crossRow, error) {
	out := make([][]crossRow, len(windows))
	for k := range out {
		out[k] = make([]crossRow, 0, len(codes))
	}
	if len(windows) == 0 {
		return out, nil
	}
	barFrom, extFrom, to := windows[0].barFrom, windows[0].extFrom, windows[len(windows)-1].d
	fused := s.duckVarFused(ctx)
	var bars []panelBar
	var exts []panelExt
	var adj []float64
	for batch := range slices.Chunk(codes, mfPanelBatch(barFrom, to)) {
		// 只取这一批里的代码：两头的范围条件让库跳过无关的数据块，IN 把夹在中间的场内基金挡在外面
		in := `code >= ? AND code <= ? AND code IN (` + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + `)`
		barArgs, extArgs := []any{barFrom, to, batch[0], batch[len(batch)-1]}, []any{extFrom, to, batch[0], batch[len(batch)-1]}
		for _, code := range batch {
			barArgs, extArgs = append(barArgs, code), append(extArgs, code)
		}
		bars, exts = bars[:0], exts[:0]
		barAt, extAt := make([][2]int, len(batch)), make([][2]int, len(batch)) // 第 i 只的行的起止位置
		// 每只证券的行拼成几个等长的列表一次取回：比一行一行取快四五倍。列表里的顺序不保证，取回后按日期排。
		// ln 交给库算，表达式与 crossRowsSQL 相同；没有除权的日子是 ln(1)=0
		if err := loadLists(ctx, s.duckRead, batch, `SELECT code, list(d), list(close), list(ln(CASE WHEN mult > 0 THEN mult ELSE 1 END))
			FROM stock_bar WHERE d > ? AND d <= ? AND close > 0 AND `+in+` GROUP BY code`,
			barArgs, 3, func(i int, cols [][]any) error {
				start := len(bars)
				for k := range cols[0] {
					d, ok := listInt(cols[0][k])
					c, okC := cols[1][k].(float64)
					m, okM := cols[2][k].(float64)
					if !ok || !okC || !okM {
						return errPanelValue
					}
					bars = append(bars, panelBar{d: d, close: c, mult: m})
				}
				slices.SortFunc(bars[start:], func(a, b panelBar) int { return a.d - b.d })
				barAt[i] = [2]int{start, len(bars)}
				return nil
			}); err != nil {
			return nil, err
		}
		if err := loadLists(ctx, s.duckRead, batch, `SELECT code, list(d), list(pe_ttm), list(pb), list(amount)
			FROM stock_daily_ext WHERE d > ? AND d <= ? AND `+in+` GROUP BY code`,
			extArgs, 4, func(i int, cols [][]any) error {
				start := len(exts)
				for k := range cols[0] {
					d, ok := listInt(cols[0][k])
					e := panelExt{d: d}
					okPE, okPB, okAmt := listFloat(cols[1][k], &e.pe), listFloat(cols[2][k], &e.pb), listFloat(cols[3][k], &e.amount)
					if !ok || !okPE || !okPB || !okAmt {
						return errPanelValue
					}
					exts = append(exts, e)
				}
				slices.SortFunc(exts[start:], func(a, b panelExt) int { return a.d - b.d })
				extAt[i] = [2]int{start, len(exts)}
				return nil
			}); err != nil {
			return nil, err
		}
		// 先走一遍，把还没问过库的 exp 参数收齐，一次问完再算
		var missing []float64
		seen := map[float64]bool{}
		for i := range batch {
			for _, w := range windows {
				sum := 0.0
				for _, b := range windowBars(bars[barAt[i][0]:barAt[i][1]], w) {
					if b.mult == 0 {
						continue
					}
					sum += b.mult
					if _, ok := exp[sum]; sum != 0 && !ok && !seen[sum] {
						seen[sum] = true
						missing = append(missing, sum)
					}
				}
			}
		}
		if err := s.duckExp(ctx, missing, exp); err != nil {
			return nil, err
		}
		for i, code := range batch {
			for k, w := range windows {
				row := crossRow{code: code}
				adj = duckCrossBars(&row, windowBars(bars[barAt[i][0]:barAt[i][1]], w), exp, adj, fused)
				if row.lastD == 0 {
					continue // 窗口内没有日线：不进截面
				}
				duckCrossExt(&row, exts[extAt[i][0]:extAt[i][1]], w)
				out[k] = append(out[k], row)
			}
		}
	}
	return out, nil
}

var errPanelValue = errors.New("多因子取数：列表里的值类型不对")

// loadLists 执行“每只证券一行、各列是等长列表”的查询，对 batch（升序）里的证券调用 add：i 是它在 batch 里的位置，
// cols 是它的各列。行序不保证；不在 batch 里的代码跳过。
func loadLists(ctx context.Context, db *sql.DB, batch []string, query string, args []any, n int, add func(i int, cols [][]any) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var code string
	raw, dest, cols := make([]any, n), make([]any, n+1), make([][]any, n)
	dest[0] = &code
	for k := range raw {
		dest[k+1] = &raw[k]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		i, ok := slices.BinarySearch(batch, code)
		if !ok {
			continue
		}
		for k, v := range raw {
			list, ok := v.([]any)
			if !ok || (k > 0 && len(list) != len(cols[0])) {
				return errPanelValue
			}
			cols[k] = list
		}
		if err := add(i, cols); err != nil {
			return err
		}
	}
	return rows.Err()
}

func listInt(v any) (int, bool) {
	switch x := v.(type) {
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	}
	return 0, false
}

// listFloat 把列表里的一个值放进 dst；NULL 留空。
func listFloat(v any, dst *sql.NullFloat64) bool {
	if v == nil {
		return true
	}
	x, ok := v.(float64)
	*dst = sql.NullFloat64{Float64: x, Valid: ok}
	return ok
}

// duckExpChunk 是一次问库多少个 exp。
const duckExpChunk = 400

// duckExp 让 DuckDB 算 exp（它的数学库和 Go 的 math.Exp 可能差最后一位），结果记进 known。
func (s *Store) duckExp(ctx context.Context, args []float64, known map[float64]float64) error {
	for chunk := range slices.Chunk(args, duckExpChunk) {
		params := make([]any, len(chunk))
		for i, x := range chunk {
			params[i] = x
		}
		rows, err := s.duckRead.QueryContext(ctx, `SELECT x, exp(x) FROM (VALUES `+
			strings.TrimSuffix(strings.Repeat("(CAST(? AS DOUBLE)),", len(chunk)), ",")+`) t(x)`, params...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var x, v float64
			if err := rows.Scan(&x, &v); err != nil {
				rows.Close()
				return err
			}
			known[x] = v
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// duckCrossBars 照 crossRowsSQL 的 w / r / px 三段，用一个决策日窗口内的日线（升序，mult 为 ln 乘数）填好行情字段。
// adj 是可复用的缓冲，返回它以便下次接着用。窗口内没有日线时 row.lastD 保持 0。fused 见 duckVarFused。
//
// 收盘价、复权价与 SQL 逐位相同的前提：窗口内累加的 ln 至多两个非零项（加法与结合顺序无关）；三次及以上除权挤在
// 130 天里时，DuckDB 窗口聚合的结合顺序不保证与这里的顺序累加一致，末位可能差 1。
// 方差按 DuckDB VAR_POP 的逐行更新公式、日期升序计算；原 SQL 的聚合是并行的，同一份数据连跑两次末位也可能不同。
func duckCrossBars(row *crossRow, bars []panelBar, exp map[float64]float64, adj []float64, fused bool) []float64 {
	adj = adj[:0]
	n := len(bars)
	if n == 0 {
		return adj
	}
	sum, factor := 0.0, 1.0
	for _, b := range bars {
		if b.mult != 0 {
			sum += b.mult
			if factor = 1; sum != 0 {
				factor = exp[sum]
			}
		}
		adj = append(adj, float64(b.close*factor))
	}
	row.lastD, row.close, row.p0 = bars[n-1].d, bars[n-1].close, adj[n-1]
	if n >= 21 {
		row.p20 = sql.NullFloat64{Float64: adj[n-21], Valid: true}
	}
	if n >= 61 {
		row.p60 = sql.NullFloat64{Float64: adj[n-61], Valid: true}
	}
	var v duckVar
	for k := max(1, n-20); k < n; k++ {
		v.add(adj[k]/adj[k-1]-1, fused)
	}
	if row.n20 = int(v.count); v.count > 0 {
		row.var20 = sql.NullFloat64{Float64: v.pop(), Valid: true}
	}
	return adj
}

// duckVar 是 DuckDB VAR_POP 的逐行更新（Welford）。
type duckVar struct{ count, mean, squares float64 }

func (v *duckVar) add(x float64, fused bool) {
	v.count++
	next := v.mean + float64((x-v.mean)/v.count)
	if fused {
		v.squares = math.FMA(x-next, x-v.mean, v.squares)
	} else {
		v.squares += float64((x - next) * (x - v.mean))
	}
	v.mean = next
}

func (v *duckVar) pop() float64 {
	if v.count > 1 {
		return v.squares / v.count
	}
	return 0
}

var duckFused struct {
	once  sync.Once
	fused bool
}

// duckVarFused 报告这份 DuckDB 更新方差的平方和时是不是把“乘完再加”合成一步（FMA）：ARM 上的编译器默认会合，
// x86-64 不会，合不合差最后一位。让库自己算一组数，看和哪种算法逐位相同；都对不上时按处理器架构猜。
func (s *Store) duckVarFused(ctx context.Context) bool {
	duckFused.once.Do(func() {
		duckFused.fused = runtime.GOARCH == "arm64"
		xs := []float64{0.013, -0.027, 0.0041, 0.019, -0.0083}
		for i := 0; i < 64; i++ { // 找一组两种算法结果不同的数
			var plain, fused duckVar
			for _, x := range xs {
				plain.add(x, false)
				fused.add(x, true)
			}
			if plain.pop() == fused.pop() {
				xs[i%len(xs)] *= 1.0000001192092896
				continue
			}
			args := make([]any, len(xs))
			for k, x := range xs {
				args[k] = x
			}
			var got float64
			if err := s.duckRead.QueryRowContext(ctx, `SELECT VAR_POP(x) FROM (VALUES `+
				strings.TrimSuffix(strings.Repeat("(CAST(? AS DOUBLE)),", len(xs)), ",")+`) t(x)`, args...).Scan(&got); err != nil {
				return
			}
			switch got {
			case fused.pop():
				duckFused.fused = true
			case plain.pop():
				duckFused.fused = false
			}
			return
		}
	})
	return duckFused.fused
}

// duckCrossExt 照 crossRowsSQL 的 ext 段填估值与成交额：窗口内最新的非空 PE / PB，成交额大于 0 的日子取均值。
// 均值的累加顺序照原 SQL 最常见的执行顺序：先 PB 非空的日子、后 PB 为空的日子，各自从新到旧
// （原 SQL 按 (证券, PB 是否为空) 分区、日期降序开窗口后再聚合）。窗口里 PB 有空有不空时，原 SQL 自己两次运行的末位也可能不同。
func duckCrossExt(row *crossRow, exts []panelExt, w mfWindow) {
	lo := sort.Search(len(exts), func(i int) bool { return exts[i].d > w.extFrom })
	hi := sort.Search(len(exts), func(i int) bool { return exts[i].d > w.d })
	total, count := 0.0, 0
	for _, pbNull := range [2]bool{false, true} {
		for i := hi - 1; i >= lo; i-- {
			e := exts[i]
			if !row.pe.Valid {
				row.pe = e.pe
			}
			if !row.pb.Valid {
				row.pb = e.pb
			}
			if e.pb.Valid != pbNull && e.amount.Valid && e.amount.Float64 > 0 {
				total += e.amount.Float64
				count++
			}
		}
	}
	if count > 0 {
		row.amount = sql.NullFloat64{Float64: total / float64(count), Valid: true}
	}
}

// fundRow 是一期财报里多因子用到的字段。
type fundRow struct {
	report, published                   string
	roe, profit, revenue, yield, debtRt sql.NullFloat64
}

// fundamentalHistory 把财报整张表读进内存，按证券分组（多期回测只读这一次，代替每个决策日一次全表排名）。
func (s *Store) fundamentalHistory(ctx context.Context) (map[string][]fundRow, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio FROM stock_fundamental`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]fundRow{}
	dates := map[string]string{} // 日期字符串只有几千种，共用一份
	share := func(raw sql.RawBytes) string {
		if v, ok := dates[string(raw)]; ok {
			return v
		}
		v := string(raw)
		dates[v] = v
		return v
	}
	var code, report, published sql.RawBytes
	for rows.Next() {
		var r fundRow
		if err := rows.Scan(&code, &report, &published, &r.roe, &r.profit, &r.revenue, &r.yield, &r.debtRt); err != nil {
			return nil, err
		}
		r.report, r.published = share(report), share(published)
		out[string(code)] = append(out[string(code)], r)
	}
	return out, rows.Err()
}

// fundamentalAt 与 fundamentalsAt 同口径：date 之前已发布的财报里报告期最新的一期。
func fundamentalAt(code string, history []fundRow, date string) (ds.Fundamental, bool) {
	best := -1
	for i, r := range history {
		if r.published < date && (best < 0 || r.report > history[best].report) {
			best = i
		}
	}
	if best < 0 {
		return ds.Fundamental{}, false
	}
	r := history[best]
	return ds.Fundamental{Code: code, ReportDate: r.report, Published: r.published, ROE: nullFloatPtr(r.roe), ProfitYoY: nullFloatPtr(r.profit),
		RevenueYoY: nullFloatPtr(r.revenue), DivYieldTTM: nullFloatPtr(r.yield), DebtRatio: nullFloatPtr(r.debtRt)}, true
}

// MultiFactorStaticVersion 是多因子回测读到、但不跟行情库版本走的那部分数据的摘要：股票清单与退市日、
// 简称（按它判断 ST）、主行业（单行业持股上限）。存下来的回测结果按它判断还能不能用。
func (s *Store) MultiFactorStaticVersion(ctx context.Context) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.code, COALESCE(n.name, ''), l.delisted, CASE WHEN l.delisted=1 THEN COALESCE(l.last_date, 0) ELSE 0 END
		FROM stock_list l LEFT JOIN security_name n ON n.code=l.code WHERE l.kind='stock' ORDER BY l.code`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var code, name string
		var delisted, last int
		if err := rows.Scan(&code, &name, &delisted, &last); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\n", code, name, delisted, last)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if err := s.hashIndustries(ctx, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), nil
}

func (s *Store) hashIndustries(ctx context.Context, h hash.Hash) error {
	industries, err := s.AllPrimaryIndustries(ctx)
	if err != nil {
		return err
	}
	for _, code := range slices.Sorted(maps.Keys(industries)) {
		fmt.Fprintf(h, "%s\x00%s\n", code, industries[code].Name)
	}
	return nil
}

// MultiFactorCheckVersions 给体检的历史版本加上选股实际使用的名单。
// 同一批策略只读一次主行业和风险警示名单，普通改名不改变体检有效性。
func (s *Store) MultiFactorCheckVersions(ctx context.Context, keys ...string) (map[string]string, error) {
	versions := make(map[string]string)
	for _, key := range keys {
		if strings.HasPrefix(key, StrategyKeyMF) {
			versions[key] = ""
		}
	}
	if len(versions) == 0 {
		return versions, nil
	}
	// 近期写入期间仍可按历史前缀和名单复核旧体检。把更新错误一并返回，禁止用半截版本发布新结果。
	base, versionErr := s.MultiFactorDataVersion(ctx)
	if versionErr != nil && (base == "" || !errors.Is(versionErr, ErrMarketChanging)) {
		return nil, versionErr
	}
	history, latest, _ := strings.Cut(base, "/")
	for key := range versions {
		versions[key] = base
	}
	items, err := s.MultiFactorStrategies(ctx)
	if err != nil {
		return nil, err
	}
	var st, industry string
	for _, item := range items {
		key := StrategyKeyMF + strconv.FormatInt(item.ID, 10)
		if _, ok := versions[key]; !ok {
			continue
		}
		v := ""
		if item.Spec.ExcludeST {
			if st == "" {
				st, err = s.stVersion(ctx)
				if err != nil {
					return nil, err
				}
			}
			v += "+st:" + st
		}
		if item.Spec.MaxPerIndustry > 0 && item.Spec.MaxPerIndustry < item.Spec.TopN {
			if industry == "" {
				industry, err = s.industryVersion(ctx)
				if err != nil {
					return nil, err
				}
			}
			v += "+industry:" + industry
		}
		if v != "" {
			versions[key] = history + "~" + v + "/" + latest
		}
	}
	return versions, versionErr
}

func (s *Store) stVersion(ctx context.Context) (string, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT l.code,n.name FROM stock_list l JOIN security_name n ON n.code=l.code
		WHERE l.kind='stock' ORDER BY l.code`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var code, name string
		if err := rows.Scan(&code, &name); err != nil {
			return "", err
		}
		if sim.IsSTName(name) {
			fmt.Fprintln(h, code)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), rows.Err()
}

func (s *Store) industryVersion(ctx context.Context) (string, error) {
	h := sha256.New()
	if err := s.hashIndustries(ctx, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), nil
}
