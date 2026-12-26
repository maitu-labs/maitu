package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/breadth"
	ds "market-thermometer/internal/datasource"
)

// stock_list 元数据存 SQLite (s.db)，千万级日线 stock_bar 与广度聚合表存 DuckDB (s.duck)。
const breadthMetaSchema = `
DROP TABLE IF EXISTS stock_close;
DROP TABLE IF EXISTS stock_meta;
CREATE TABLE IF NOT EXISTS stock_list (
  code TEXT PRIMARY KEY, kind TEXT NOT NULL DEFAULT 'stock', delisted INT NOT NULL DEFAULT 0,
  last_date INT, source TEXT, updated_at TEXT,
  hist_from INT
) WITHOUT ROWID;
`

// stock_list.hist_from：本地日线从哪天起是连续取全的（YYYYMMDD）。只在知道取了哪一段时才写（全市场同步、
// 按需取一段）；NULL 表示不知道，按“历史已取全”对待（这一列出现之前的库、导入的数据都是这样）。
// 晚于 HistDeepBefore 的算“只有近期一段”：全市场同步会把它从头补一遍。

func (s *Store) migrateBreadth() error {
	if _, err := s.db.Exec(breadthMetaSchema); err != nil {
		return err
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stock_list') WHERE name='kind'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.db.Exec(`ALTER TABLE stock_list ADD COLUMN kind TEXT NOT NULL DEFAULT 'stock'`); err != nil {
			return err
		}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stock_list') WHERE name='hist_from'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		_, err := s.db.Exec(`ALTER TABLE stock_list ADD COLUMN hist_from INT`)
		return err
	}
	return nil
}

// HistDeepBefore：历史起点不晚于这一天的算取全了。全市场同步的起点最晚就是这一天（job.stockFetchFrom）。
const HistDeepBefore = "2008-06-01"

func dateInt(d string) int {
	n, _ := strconv.Atoi(strings.ReplaceAll(d, "-", ""))
	return n
}

func intDate(n int) string {
	s := strconv.Itoa(n)
	if len(s) != 8 {
		return s
	}
	return s[:4] + "-" + s[4:6] + "-" + s[6:]
}

type StockInfo struct {
	ds.Stock
	LastDate string
	HistFrom string // 本地日线从哪天起是取全的；空为不知道（按取全对待）
}

// Shallow 表示这只证券本地只有近期一段日线，更早的历史还没取（见 stock_list.hist_from）。
func (x StockInfo) Shallow() bool { return x.LastDate != "" && x.HistFrom > HistDeepBefore }

// MarkHistoryShallow 把这些证券标成“只有近期一段”，下一次全市场同步会把它们的日线从头取一遍。
// 用来修这一列出现之前就被按需取数截短的证券（库里是 NULL，程序认不出来）。只动有日线、没退市的；返回标了几只。
func (s *Store) MarkHistoryShallow(ctx context.Context, codes []string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, code := range codes {
		res, err := tx.ExecContext(ctx, `UPDATE stock_list SET hist_from=last_date WHERE code=? AND last_date IS NOT NULL AND delisted=0`, code)
		if err != nil {
			return 0, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, tx.Commit()
}

// BarCover 是一次取数覆盖的日期范围：From 起、To 止（含）都向数据源要过；To 为空表示一直到最新。
type BarCover struct{ From, To string }

func (s *Store) UpsertStockList(ctx context.Context, stocks []ds.Stock, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT INTO stock_list(code,kind,delisted,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(code) DO UPDATE SET kind=excluded.kind, delisted=excluded.delisted, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer st.Close()
	old, err := tx.PrepareContext(ctx, `SELECT kind,delisted FROM stock_list WHERE code=? AND COALESCE(last_date,0)>0`)
	if err != nil {
		return err
	}
	defer old.Close()
	retyped, listingChanged := false, false
	for _, x := range stocks {
		kind := x.Kind
		if kind == "" {
			kind = ds.KindOf(x.Code)
		}
		var was string
		var delisted bool
		if err := old.QueryRowContext(ctx, x.Code).Scan(&was, &delisted); err != nil && err != sql.ErrNoRows {
			return err
		}
		retyped = retyped || (was != "" && was != kind)
		listingChanged = listingChanged || (was != "" && delisted != x.Delisted)
		if _, err := st.ExecContext(ctx, x.Code, kind, x.Delisted, ts(now)); err != nil {
			return err
		}
	}
	if retyped || listingChanged {
		minDay := 0 // 证券类别变更影响全部历史截面，退市状态只影响近期。
		if !retyped {
			minDay = dateInt(time.Now().Format(time.DateOnly))
		}
		if err := advanceScreenerVersions(ctx, tx, minDay); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// StocksListedSince 返回 since 起写入过的在市证券：since 取最近一次成功取清单的时间时，就是那份清单
// （加上此后加入的自选等），不含清单里已经没有的证券。
func (s *Store) StocksListedSince(ctx context.Context, since time.Time) ([]ds.Stock, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code, kind FROM stock_list WHERE updated_at >= ? AND delisted = 0 ORDER BY code`, ts(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ds.Stock
	for rows.Next() {
		var x ds.Stock
		if err := rows.Scan(&x.Code, &x.Kind); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) StockList(ctx context.Context) ([]StockInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code, kind, delisted, COALESCE(last_date,0), COALESCE(hist_from,0) FROM stock_list ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StockInfo
	for rows.Next() {
		var x StockInfo
		var last, hist int
		if err := rows.Scan(&x.Code, &x.Kind, &x.Delisted, &last, &hist); err != nil {
			return nil, err
		}
		if last > 0 {
			x.LastDate = intDate(last)
		}
		if hist > 0 {
			x.HistFrom = intDate(hist)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SaveStockBars(ctx context.Context, source string, bars map[string][]ds.StockBar) error {
	return s.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{source: bars}, nil)
}

// SaveStockPack 在同一事务里只插入缺失的日线（保留已有收盘与除权乘数），更新盘后包的开高低与成交。
func (s *Store) SaveStockPack(ctx context.Context, source string, bars map[string][]ds.StockBar, ext map[string][]ds.StockExt) error {
	return s.saveStockBatch(ctx, map[string]map[string][]ds.StockBar{source: bars}, ext, nil, ` ON CONFLICT(code,d) DO NOTHING`)
}

const stockBarUpsert = ` ON CONFLICT(code,d) DO UPDATE SET close=excluded.close, mult=excluded.mult, source=excluded.source`

// SaveStockBatch 在同一个 DuckDB 事务里写入日线（来源 → 代码 → 日线）与同一批拉取顺带记下的扩展字段
// （开高低、成交、估值），再推进 stock_list.last_date。两者分开提交时，中途取消或进程重启会留下
// “有收盘价、没有开高低”的日线：之后的增量同步只回看最近 15 天，历史 K 线就永远画不出蜡烛。
func (s *Store) SaveStockBatch(ctx context.Context, bySource map[string]map[string][]ds.StockBar, ext map[string][]ds.StockExt) error {
	return s.saveStockBatch(ctx, bySource, ext, nil, stockBarUpsert)
}

// SaveStockBatchCovering 同 SaveStockBatch，并记下每只证券这次向数据源要的是哪一段（代码 → 范围），
// 用来维护 stock_list.hist_from。没列出的代码不动它的 hist_from。
func (s *Store) SaveStockBatchCovering(ctx context.Context, bySource map[string]map[string][]ds.StockBar, ext map[string][]ds.StockExt, cover map[string]BarCover) error {
	return s.saveStockBatch(ctx, bySource, ext, cover, stockBarUpsert)
}

type barRow struct {
	code  string
	d     int
	close float64
	mult  float64
}

// ValidateStockBars 在导入登记证券和写日线之前共用，避免整批中含无效价格或乘数。
func ValidateStockBars(code string, bars []ds.StockBar) error {
	if !ds.SixDigitCode(code) {
		return fmt.Errorf("证券代码 %q 应为六位数字", code)
	}
	for _, b := range bars {
		if !ds.ValidBarValue(b.Close) || !ds.ValidBarValue(b.Mult) {
			return fmt.Errorf("%s %s 的收盘价或除权乘数不合法", code, b.Date)
		}
	}
	return nil
}

// flattenStockBars 去重（同一天以后出现的为准）并记下每只的最后日期。
func flattenStockBars(bars map[string][]ds.StockBar) ([]barRow, map[string]int) {
	lastByCode := make(map[string]int, len(bars))
	var flat []barRow
	for code, bs := range bars {
		seen := make(map[int]int, len(bs))
		last := 0
		baseIdx := len(flat)
		for _, b := range bs {
			d := dateInt(b.Date)
			last = max(last, d)
			if pos, ok := seen[d]; ok {
				flat[baseIdx+pos] = barRow{code: code, d: d, close: b.Close, mult: b.Mult}
			} else {
				seen[d] = len(flat) - baseIdx
				flat = append(flat, barRow{code: code, d: d, close: b.Close, mult: b.Mult})
			}
		}
		if last > 0 {
			lastByCode[code] = last
		}
	}
	return flat, lastByCode
}

// RETURNING 只有新值。写前按主键取旧值，一次区分重复数据、只换来源与收盘价或乘数订正。
func changedStockBars(ctx context.Context, tx *sql.Tx, source string, bars []barRow, day *int, changes outcomeChanges) ([][]any, error) {
	var values [][]any
	for part := range slices.Chunk(bars, 2000) {
		type key struct {
			code string
			d    int
		}
		type previous struct {
			close, mult float64
			source      string
		}
		// 同一代码的输入在 flat 内连续。按代码和区间查，避免每批扫描全部历史。
		lo, hi := part[0].d, part[0].d
		var args []any
		old := make(map[key]*previous, len(part))
		for i, r := range part {
			old[key{r.code, r.d}] = nil
			if i == 0 || part[i-1].code != r.code {
				args = append(args, r.code)
			}
			lo, hi = min(lo, r.d), max(hi, r.d)
		}
		rows, err := tx.QueryContext(ctx, "SELECT code,d,close,mult,source FROM stock_bar WHERE code IN ("+placeholders(len(args))+") AND d BETWEEN ? AND ?", append(args, lo, hi)...)
		if err != nil {
			return nil, err
		}
		var k key
		var prev previous
		for rows.Next() {
			if err := rows.Scan(&k.code, &k.d, &prev.close, &prev.mult, &prev.source); err != nil {
				rows.Close()
				return nil, err
			}
			if _, wanted := old[k]; wanted {
				row := prev
				old[k] = &row
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		var closes []any
		for _, r := range part {
			prev := old[key{r.code, r.d}]
			if prev != nil && prev.close == r.close {
				// 腾讯回看近期行情常常不带除权标注，不能抹掉同一原价上已经核实的乘数。
				if source == "tencent" && r.mult == 1 && prev.mult != 1 {
					continue
				}
				if prev.mult == r.mult && prev.source == source {
					continue
				}
			}
			if prev == nil || prev.close != r.close || prev.mult != r.mult {
				if *day < 0 || r.d < *day {
					*day = r.d
				}
				if prev != nil && prev.close != r.close {
					closes = append(closes, r.code, r.d)
				} else if prev != nil {
					changes[r.code] = append(changes[r.code], intDate(r.d))
				}
			}
			values = append(values, []any{r.code, r.d, r.close, r.mult, source})
		}
		if len(closes) > 0 {
			if err := recordCloseChanges(ctx, tx, closes, changes); err != nil {
				return nil, err
			}
		}
	}
	return values, nil
}

// 停牌时沿用前收。按订正前的日线找到下一个收盘日，只把此前沿用旧价的入场算进去。
func recordCloseChanges(ctx context.Context, tx *sql.Tx, pairs []any, changes outcomeChanges) error {
	values := strings.TrimSuffix(strings.Repeat("(?,?),", len(pairs)/2), ",")
	rows, err := tx.QueryContext(ctx, `WITH edits(code,d) AS (VALUES `+values+`)
		SELECT e.code,e.d,COALESCE((SELECT MIN(b.d) FROM stock_bar b WHERE b.code=e.code AND b.d>e.d),99991231)
		FROM edits e`, pairs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var day, next int
		if err := rows.Scan(&code, &day, &next); err != nil {
			return err
		}
		changes[code] = append(changes[code], intDate(day)+"/"+intDate(next))
	}
	return rows.Err()
}

func (s *Store) saveStockBatch(ctx context.Context, bySource map[string]map[string][]ds.StockBar, ext map[string][]ds.StockExt, cover map[string]BarCover, conflict string) error {
	type sourceRows struct {
		source string
		flat   []barRow
		last   map[string]int
	}
	var batches []sourceRows
	for _, source := range slices.Sorted(maps.Keys(bySource)) {
		for code, bars := range bySource[source] {
			if err := ValidateStockBars(code, bars); err != nil {
				return err
			}
		}
		flat, last := flattenStockBars(bySource[source])
		if len(flat) > 0 {
			batches = append(batches, sourceRows{source, flat, last})
		}
	}
	extRows := flattenStockExt(ext)
	if len(batches) == 0 && len(extRows) == 0 {
		return nil
	}

	minDay := math.MaxInt
	for _, b := range batches {
		for _, r := range b.flat {
			minDay = min(minDay, r.d)
		}
	}
	for _, r := range extRows {
		minDay = min(minDay, r.d)
	}
	changes := outcomeChanges{}
	return s.writeMarketChanges(ctx, &minDay, func(dtx *sql.Tx) error {
		minDay = -1
		// 先写日线再写扩展：扩展的高低价防御修正会联表 stock_bar.close。
		for _, b := range batches {
			if b.source == "tencent" {
				if err := queueTencent(ctx, dtx, b.last); err != nil {
					return err
				}
			}
			const insert = `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `
			if conflict == stockBarUpsert {
				rows, err := changedStockBars(ctx, dtx, b.source, b.flat, &minDay, changes)
				if err != nil {
					return err
				}
				if err := bulkUpsert(ctx, dtx, insert, conflict, 5, rows, 600); err != nil {
					return err
				}
			} else {
				rows := make([][]any, len(b.flat))
				for i, r := range b.flat {
					rows[i] = []any{r.code, r.d, r.close, r.mult, b.source}
				}
				if err := bulkUpsert(ctx, dtx, insert, conflict+" RETURNING d", 5, rows, 600, &minDay); err != nil {
					return err
				}
			}
			first, last := b.flat[0].d, b.flat[0].d
			for _, r := range b.flat {
				first, last = min(first, r.d), max(last, r.d)
			}
			if err := noteBarDaysTx(ctx, dtx, first, last); err != nil {
				return err
			}
		}
		return upsertStockExtTx(ctx, dtx, extRows, false, &minDay)
	}, func() error {
		var err error
		for _, b := range batches {
			err = errors.Join(err, s.advanceStockLastDates(ctx, b.source, b.last, cover))
		}
		return err
	}, changes)
}

// advanceStockLastDates 推进 SQLite 里的日期索引（供下次增量续传）。DuckDB 已提交：即使请求同时取消也要写完。
// hist_from 与 last_date 在同一条语句里写：分开写的话，中间重启会留下“有日线、看着像取全了”的证券。
//   - 第一次有日线：记这次取数的起点；
//   - 原来是 NULL（不知道，按取全对待）：保持 NULL；
//   - 这次的起点更早、并且和本地已有的一段接得上（取到的终点不早于原起点的前一天）：前移到这次的起点；
//   - 其余（普通的增量、接不上的一段）：不动。
func (s *Store) advanceStockLastDates(ctx context.Context, source string, lastByCode map[string]int, cover map[string]BarCover) error {
	if len(lastByCode) == 0 {
		return nil
	}
	ctx, finishMetadata := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishMetadata()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	upd, err := tx.PrepareContext(ctx, `UPDATE stock_list SET
		hist_from=CASE WHEN ?1=0 THEN hist_from
			WHEN last_date IS NULL THEN ?1
			WHEN hist_from IS NULL THEN NULL
			WHEN ?1<hist_from AND ?2>=hist_from THEN ?1
			ELSE hist_from END,
		last_date=MAX(COALESCE(last_date,0), ?3), source=?4 WHERE code=?5`)
	if err != nil {
		return err
	}
	defer upd.Close()
	for code, last := range lastByCode {
		from, reach := 0, 0
		if c, ok := cover[code]; ok && c.From != "" {
			from, reach = dateInt(c.From), 99991231
			if t, err := time.Parse(time.DateOnly, c.To); err == nil {
				reach = dateInt(t.AddDate(0, 0, 1).Format(time.DateOnly))
			}
		}
		if _, err := upd.ExecContext(ctx, from, reach, last, source, code); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// StockBarAtOrBefore 返回当日或之前最近一根有效日线，供停牌时沿用前收。
func (s *Store) StockBarAtOrBefore(ctx context.Context, code, date string) (ds.StockBar, bool, error) {
	var b ds.StockBar
	var d int
	err := s.duckRead.QueryRowContext(ctx, `SELECT d, close, mult FROM stock_bar
		WHERE code=? AND d<=? AND close>0 ORDER BY d DESC LIMIT 1`, code, dateInt(date)).Scan(&d, &b.Close, &b.Mult)
	if err == sql.ErrNoRows {
		return b, false, nil
	}
	if err != nil {
		return b, false, err
	}
	b.Date = intDate(d)
	return b, true, nil
}

func (s *Store) StockBars(ctx context.Context, code, after string) ([]ds.StockBar, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT d, close, mult FROM stock_bar WHERE code=? AND d>? ORDER BY d`, code, dateInt(after))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ds.StockBar
	for rows.Next() {
		var d int
		var b ds.StockBar
		if err := rows.Scan(&d, &b.Close, &b.Mult); err != nil {
			return nil, err
		}
		b.Date = intDate(d)
		out = append(out, b)
	}
	return out, rows.Err()
}

type StockStats struct {
	Stocks   int    `json:"stocks"`
	WithBars int    `json:"withBars"`
	Delisted int    `json:"delisted"`
	Funds    int    `json:"funds"`
	First    string `json:"first"`
	Last     string `json:"last"` // 全市场日线到哪天：当天只有一部分股票时是上一个够数的交易日（见 fullMarketDay）
}

func (s *Store) StockStats(ctx context.Context) (StockStats, error) {
	var st StockStats
	var last int
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(kind='stock'),0), COALESCE(SUM(kind='stock' AND last_date IS NOT NULL),0),
		COALESCE(SUM(kind='stock' AND delisted=1 AND last_date IS NOT NULL),0),
		COALESCE(SUM(kind='fund' AND last_date IS NOT NULL),0), COALESCE(MAX(last_date),0) FROM stock_list`).
		Scan(&st.Stocks, &st.WithBars, &st.Delisted, &st.Funds, &last)
	if err != nil {
		return st, err
	}
	if last > 0 {
		if last, err = s.marketCutoff(ctx, last); err != nil {
			return st, err
		}
		st.Last = intDate(last)
		if first, _, err := s.barDays(ctx); err == nil && first > 0 {
			st.First = intDate(first)
		}
	}
	return st, nil
}

// BarCoverage 是全市场日线回填的整体进度：已有日线的证券数与要取日线的证券总数（股票，funds 为 true 时加场内基金）。
// 已退市且已有日线的不会再取，两边都不算。
func (s *Store) BarCoverage(ctx context.Context, funds bool) (covered, total int, err error) {
	q := `SELECT COALESCE(SUM(last_date IS NOT NULL),0), COUNT(*) FROM stock_list WHERE NOT (delisted=1 AND last_date IS NOT NULL)`
	if !funds {
		q += ` AND kind='stock'`
	}
	err = s.db.QueryRowContext(ctx, q).Scan(&covered, &total)
	return covered, total, err
}

func (s *Store) BreadthStates(ctx context.Context) (map[string]string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, state_json FROM breadth_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var c, js string
		if err := rows.Scan(&c, &js); err != nil {
			return nil, err
		}
		out[c] = js
	}
	return out, rows.Err()
}

func (s *Store) SaveBreadth(ctx context.Context, states map[string]string, c breadth.Counts) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if len(states) > 0 {
		type stKV struct{ code, js string }
		list := make([]stKV, 0, len(states))
		for code, js := range states {
			list = append(list, stKV{code, js})
		}
		const chunk = 600
		for i := 0; i < len(list); i += chunk {
			part := list[i:min(i+chunk, len(list))]
			var sb strings.Builder
			sb.WriteString(`INSERT INTO breadth_state(code,state_json) VALUES `)
			args := make([]any, 0, len(part)*2)
			for j, x := range part {
				if j > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString(`(?,?)`)
				args = append(args, x.code, x.js)
			}
			sb.WriteString(` ON CONFLICT(code) DO UPDATE SET state_json=excluded.state_json`)
			if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
				return err
			}
		}
	}

	if len(c) > 0 {
		type ctKV struct {
			d            string
			above, total int
		}
		list := make([]ctKV, 0, len(c))
		for d, v := range c {
			list = append(list, ctKV{d, v.Above, v.Total})
		}
		const chunk = 600
		for i := 0; i < len(list); i += chunk {
			part := list[i:min(i+chunk, len(list))]
			var sb strings.Builder
			sb.WriteString(`INSERT INTO breadth_count(trade_date,above,total) VALUES `)
			args := make([]any, 0, len(part)*3)
			for j, x := range part {
				if j > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString(`(?,?,?)`)
				args = append(args, x.d, x.above, x.total)
			}
			sb.WriteString(` ON CONFLICT(trade_date) DO UPDATE SET above=breadth_count.above+excluded.above, total=breadth_count.total+excluded.total`)
			if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) BreadthCounts(ctx context.Context) ([]string, breadth.Counts, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT trade_date, above, total FROM breadth_count ORDER BY trade_date`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var dates []string
	c := breadth.Counts{}
	for rows.Next() {
		var d string
		var v breadth.Count
		if err := rows.Scan(&d, &v.Above, &v.Total); err != nil {
			return nil, nil, err
		}
		dates = append(dates, d)
		c[d] = v
	}
	return dates, c, rows.Err()
}

func (s *Store) ResetBreadth(ctx context.Context) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	if _, err := s.duck.ExecContext(ctx, `DELETE FROM breadth_state`); err != nil {
		return err
	}
	_, err := s.duck.ExecContext(ctx, `DELETE FROM breadth_count`)
	return err
}
