package store

import (
	"context"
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
  hist_from INT, val_redo INT
) WITHOUT ROWID;
`

// stock_list.hist_from：本地日线从哪天起是连续取全的（YYYYMMDD）。只在知道取了哪一段时才写（全市场同步、
// 按需取一段）；NULL 表示不知道，按“历史已取全”对待（这一列出现之前的库、导入的数据都是这样）。
// 晚于 HistDeepBefore 的算“只有近期一段”：全市场同步会把它从头补一遍。
//
// stock_list.val_redo：这只股票的估值要从头重算（1）。日线的起点前移时（补上了更早的历史）和 hist_from
// 在同一条语句里置位：估值平时只从上次算到的日期往后算，不置位的话，补上的更早日线永远没有市值和 PE。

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
		if _, err := s.db.Exec(`ALTER TABLE stock_list ADD COLUMN hist_from INT`); err != nil {
			return err
		}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stock_list') WHERE name='val_redo'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		_, err := s.db.Exec(`ALTER TABLE stock_list ADD COLUMN val_redo INT`)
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
// 用来修这一列出现之前就被按需取数截短的证券（库里是 NULL，程序认不出来）。只动有日线、没退市的；
// 返回每只有没有标上（不在清单里、还没有日线或已退市的为 false）。
func (s *Store) MarkHistoryShallow(ctx context.Context, codes []string) (map[string]bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	marked := make(map[string]bool, len(codes))
	for _, code := range codes {
		res, err := tx.ExecContext(ctx, `UPDATE stock_list SET hist_from=last_date WHERE code=? AND last_date IS NOT NULL AND delisted=0`, code)
		if err != nil {
			return nil, err
		}
		k, _ := res.RowsAffected()
		marked[code] = k > 0
	}
	return marked, tx.Commit()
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
	for _, x := range stocks {
		kind := x.Kind
		if kind == "" {
			kind = ds.KindOf(x.Code)
		}
		if _, err := st.ExecContext(ctx, x.Code, kind, x.Delisted, ts(now)); err != nil {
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

// InsertStockBarsKeepExisting 只插入本地尚无的 (code, d) 日线，已有行（含其除权 mult）一律保留（P10-A1 盘后包）。
func (s *Store) InsertStockBarsKeepExisting(ctx context.Context, source string, bars map[string][]ds.StockBar) error {
	return s.saveStockBatch(ctx, map[string]map[string][]ds.StockBar{source: bars}, nil, nil, ` ON CONFLICT(code,d) DO NOTHING`)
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

	s.duckWriteMu.Lock()
	dtx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		s.duckWriteMu.Unlock()
		return err
	}
	// 先写日线再写扩展：扩展的高低价防御修正会联表 stock_bar.close。
	for _, b := range batches {
		rows := make([][]any, len(b.flat))
		for i, r := range b.flat {
			rows[i] = []any{r.code, r.d, r.close, r.mult, b.source}
		}
		if err := bulkUpsert(ctx, dtx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `, conflict, 5, rows, 600); err != nil {
			dtx.Rollback()
			s.duckWriteMu.Unlock()
			return err
		}
		first, last := b.flat[0].d, b.flat[0].d
		for _, r := range b.flat {
			first, last = min(first, r.d), max(last, r.d)
		}
		if err := noteBarDaysTx(ctx, dtx, first, last); err != nil {
			dtx.Rollback()
			s.duckWriteMu.Unlock()
			return err
		}
	}
	if err := upsertStockExtTx(ctx, dtx, extRows, false); err != nil {
		dtx.Rollback()
		s.duckWriteMu.Unlock()
		return err
	}
	err = dtx.Commit()
	s.duckWriteMu.Unlock()
	if err != nil {
		return err
	}
	// 日线已经提交：日期索引没推进成功也要加版本号，否则按版本缓存的结果会一直是旧的。
	for _, b := range batches {
		err = errors.Join(err, s.advanceStockLastDates(ctx, b.source, b.last, cover))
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
	return errors.Join(err, s.bumpScreenerDataVersion(ctx, minDay))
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
		val_redo=CASE WHEN ?1<>0 AND last_date IS NOT NULL AND hist_from IS NOT NULL AND ?1<hist_from AND ?2>=hist_from THEN 1
			ELSE val_redo END,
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

// HistoryCoverage 是全市场日线“历史取全了没有”的进度：有日线的在市证券数，以及其中只有近期一段的
// （stock_list.hist_from 晚于 HistDeepBefore）。只数股票，funds 为 true 时加场内基金。
func (s *Store) HistoryCoverage(ctx context.Context, funds bool) (shallow, withBars int, err error) {
	q := `SELECT COALESCE(SUM(hist_from > ?),0), COUNT(*) FROM stock_list WHERE last_date IS NOT NULL AND delisted=0`
	if !funds {
		q += ` AND kind='stock'`
	}
	err = s.db.QueryRowContext(ctx, q, dateInt(HistDeepBefore)).Scan(&shallow, &withBars)
	return shallow, withBars, err
}

// HistoryProgress 是“历史取全了的 / 清单里要取日线的”证券数（首次初始化第二遍的进度）：有日线、
// 并且不是只有近期一段的算取全；已退市且已有日线的不会再取，两边都不算。funds 为 true 时加场内基金。
func (s *Store) HistoryProgress(ctx context.Context, funds bool) (deep, total int, err error) {
	q := `SELECT COALESCE(SUM(last_date IS NOT NULL AND (hist_from IS NULL OR hist_from <= ?)),0), COUNT(*)
		FROM stock_list WHERE NOT (delisted=1 AND last_date IS NOT NULL)`
	if !funds {
		q += ` AND kind='stock'`
	}
	err = s.db.QueryRowContext(ctx, q, dateInt(HistDeepBefore)).Scan(&deep, &total)
	return deep, total, err
}

// settingLongHistoryPending：“长历史还没就绪”的记录，值是置上的时间。首次初始化第一遍开始只取近期日线之前写下；
// 只有第二遍真的收尾了才清掉（SettleLongHistory）：该补的日线、该取的场内基金、该重算的估值都做完，一只不剩
// （数据源明确答复“没有”的算做完，见 MarkHistoryChecked）。不按比例估。没有这条记录就是就绪：
// 已经完成初始化的老实例从来没有它，不受影响。
//
// 这是全站唯一的判断，拦在取数这一层：要用多年历史的查询函数在它置着时统一返回 HistoryPendingError
// （RequireLongHistory），网页、AI 工具、MCP、告警、留档、策略体检拿到的是同一个错误。只放行确实只用近期数据的
// （当日行情、近期涨跌、市值、当日 PE / PB、200 日均线、近一年内的选股条件）。
const settingLongHistoryPending = "stocks.long_history_pending"

// LongHistory 是长历史补到哪了。Pending 为总开关；其余是还没做完的数量：
// Shallow / ShallowFunds 是只有近期一段日线的股票 / 场内基金，UnfetchedStocks / UnfetchedFunds 是清单里还没有日线、
// 也还没有向数据源问出结果的，Redo 是日线已补全、估值还没按完整历史重算的股票。WithBars 是有日线的股票数（给说明用）。
type LongHistory struct {
	Pending                         bool
	Shallow, WithBars, Redo         int
	ShallowFunds                    int
	UnfetchedStocks, UnfetchedFunds int
}

// Remaining 是收尾之前还差多少件事；funds 为 false（配置了不同步场内基金）时不数基金。
func (lh LongHistory) Remaining(funds bool) int {
	n := lh.Shallow + lh.UnfetchedStocks + lh.Redo
	if funds {
		n += lh.ShallowFunds + lh.UnfetchedFunds
	}
	return n
}

// LongHistoryState 读出长历史的状态。
func (s *Store) LongHistoryState(ctx context.Context) (LongHistory, error) {
	var out LongHistory
	flag, err := s.Setting(ctx, settingLongHistoryPending)
	if err != nil {
		return out, err
	}
	out.Pending = flag != ""
	deepBefore := dateInt(HistDeepBefore)
	err = s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(kind='stock' AND last_date IS NOT NULL),0),
		COALESCE(SUM(kind='stock' AND last_date IS NOT NULL AND hist_from > ?1),0),
		COALESCE(SUM(kind<>'stock' AND last_date IS NOT NULL AND hist_from > ?1),0),
		COALESCE(SUM(kind='stock' AND last_date IS NULL AND hist_from IS NULL),0),
		COALESCE(SUM(kind<>'stock' AND last_date IS NULL AND hist_from IS NULL),0),
		COALESCE(SUM(kind='stock' AND val_redo=1),0)
		FROM stock_list WHERE delisted=0`, deepBefore).
		Scan(&out.WithBars, &out.Shallow, &out.ShallowFunds, &out.UnfetchedStocks, &out.UnfetchedFunds, &out.Redo)
	return out, err
}

// MarkLongHistoryPending 写下“长历史还没就绪”（已经写过就不动）。
func (s *Store) MarkLongHistoryPending(ctx context.Context, now time.Time) error {
	if flag, err := s.Setting(ctx, settingLongHistoryPending); err != nil || flag != "" {
		return err
	}
	if err := s.SetSetting(ctx, settingLongHistoryPending, ts(now)); err != nil {
		return err
	}
	return s.bumpScreenerDataVersion(ctx, 0)
}

// MarkHistoryChecked 记下“这些证券从 from 起向数据源问过了，它没有（更多）日线”：还没有日线的记成问过，
// 只有近期一段的记成历史已取全。这是“确定不适用”的情况，不再挡着长历史就绪；之后真取到日线时照常按取到的范围改写。
func (s *Store) MarkHistoryChecked(ctx context.Context, codes []string, from string) error {
	if len(codes) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d := dateInt(from)
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, `UPDATE stock_list SET hist_from=? WHERE code=? AND (hist_from IS NULL AND last_date IS NULL OR hist_from > ?)`, d, code, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SettleLongHistory 在记录置着时检查能不能清掉：收尾之前的事一件不剩才清（见 LongHistory.Remaining）。
// 返回现在是不是就绪。清掉时选股快照的版本加一，按完整历史重新出分位。
func (s *Store) SettleLongHistory(ctx context.Context, funds bool) (bool, error) {
	lh, err := s.LongHistoryState(ctx)
	if err != nil || !lh.Pending {
		return err == nil, err
	}
	if lh.Remaining(funds) > 0 {
		return false, nil
	}
	if err := s.SetSetting(ctx, settingLongHistoryPending, ""); err != nil {
		return false, err
	}
	return true, s.bumpScreenerDataVersion(ctx, 0)
}

// HistoryPendingError 表示长历史还没就绪，这次查询要用多年历史，现在不能给数。Code 不为空时是单只证券的历史没取全。
// 这是暂时的状态：调用方不该把它当成“算不出来”或“没有符合的”缓存、留档或回答。
type HistoryPendingError struct {
	Shallow, WithBars, Redo int
	Code                    string
}

func (e HistoryPendingError) Error() string {
	if e.Code != "" {
		return e.Code + " 更早的历史日线或估值还没补完（本地只有最近一年多），补完后才能用；全市场历史补完后会自动补上"
	}
	return HistoryPendingReason(e.Shallow, e.WithBars)
}

// IsHistoryPending 判断错误是不是“历史还在补”。
func IsHistoryPending(err error) bool {
	var e HistoryPendingError
	return errors.As(err, &e)
}

// RequireLongHistory 给要用多年历史的查询函数用：长历史没就绪时返回 HistoryPendingError，就绪时返回 nil。
func (s *Store) RequireLongHistory(ctx context.Context) error {
	lh, err := s.LongHistoryState(ctx)
	if err != nil {
		return err
	}
	if lh.Pending {
		return HistoryPendingError{Shallow: lh.Shallow, WithBars: lh.WithBars, Redo: lh.Redo}
	}
	return nil
}

// HistoryPending 报告长历史是不是还没就绪（见 settingLongHistoryPending），以及只有近期一段的 / 有日线的股票数。
func (s *Store) HistoryPending(ctx context.Context) (pending bool, shallow, withBars int, err error) {
	lh, err := s.LongHistoryState(ctx)
	return lh.Pending, lh.Shallow, lh.WithBars, err
}

// ShallowCodes 返回只有近期一段日线的证券代码。
func (s *Store) ShallowCodes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code FROM stock_list WHERE last_date IS NOT NULL AND hist_from > ?`, dateInt(HistDeepBefore))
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

// ValuationRedoCodes 返回估值要从头重算的股票（日线补上了更早的历史）。
func (s *Store) ValuationRedoCodes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code FROM stock_list WHERE val_redo=1`)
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

// ClearValuationRedo 在这些股票的估值从头算完并落库之后清掉标记。
func (s *Store) ClearValuationRedo(ctx context.Context, codes []string) error {
	if len(codes) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, `UPDATE stock_list SET val_redo=NULL WHERE code=?`, code); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// HistoryPendingReason 是历史没补完时给用户看的一句话。
func HistoryPendingReason(shallow, withBars int) string {
	if shallow == 0 && withBars > 0 {
		return "历史还在补：更早的历史日线已经取完，估值正在按完整历史重算，算完后才能用"
	}
	return fmt.Sprintf("历史还在补：全市场更早的历史日线已补全 %d / %d 只，现在本地只有最近一年多的日线，补完后才能用", withBars-shallow, withBars)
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
