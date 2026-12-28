package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// 非 A 股市场（美股等）的证券主表、日线与公司行动（market.duckdb，方案 8.8）。
// 与 A 股表完全分开：A 股的选股、广度、因子快照只读 stock_bar / stock_daily_ext，天然不会混进美股代码。
// 入库一律由宿主做，插件只返回数据；这里把插件返回的数据当不可信输入：代码格式、日期、数值有限性都要校验。
// SQL 只用两种引擎（DuckDB / 纯 Go SQLite 回退）都支持的写法。

// IntlSecurity 是 intl_security 的一行。
type IntlSecurity struct {
	Market    string `json:"market"`   // US
	Symbol    string `json:"symbol"`   // 统一写法：AAPL、BRK.B
	Exchange  string `json:"exchange"` // NASDAQ / NYSE / NYSE American / NYSE Arca / Cboe BZX
	NameCN    string `json:"nameCn"`
	NameEN    string `json:"nameEn"`
	Type      string `json:"type"` // stock / etf / index / adr
	Currency  string `json:"currency"`
	Lot       int    `json:"lot"`
	Delisted  bool   `json:"delisted"`
	UpdatedAt string `json:"updatedAt"`
}

// IntlBar 是 intl_bar 的一行；Date 为交易所当地日期。缺失的开高低量额为 0（库里存 NULL）。
type IntlBar struct {
	Date   string  `json:"date"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
	Amount float64 `json:"amount"`
	Source string  `json:"source"`
}

// IntlAction 是 intl_action 的一行：拆股比例（1 拆 4 为 4，缩股 10 合 1 为 0.1）与每股现金分红，缺失为 0（库里存 NULL）。
type IntlAction struct {
	ExDate     string  `json:"exDate"`
	SplitRatio float64 `json:"splitRatio"`
	CashDiv    float64 `json:"cashDiv"`
	Source     string  `json:"source"`
}

var (
	reIntlMarket = regexp.MustCompile(`^[A-Z]{2,8}$`)
	// 统一代码：大写字母打头，字母数字，可带一个点号类股后缀（BRK.B）；不接受 A 股的 6 位数字代码。
	reIntlSymbol = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$`)
)

// IsIntlSymbol 判断是否为合法的非 A 股统一代码（大写）。
func IsIntlSymbol(symbol string) bool { return reIntlSymbol.MatchString(symbol) }

func checkIntlKey(market, symbol string) error {
	if !reIntlMarket.MatchString(market) || market == "CN" {
		return fmt.Errorf("intl: 非法市场 %q", market)
	}
	if !reIntlSymbol.MatchString(symbol) {
		return fmt.Errorf("intl: 非法代码 %q", symbol)
	}
	return nil
}

func finitePos(v float64) bool { return v > 0 && !math.IsInf(v, 0) }

// nullPos 把非正或非有限的可选数值存成 NULL（不用 0 冒充缺失）。
func nullPos(v float64) any {
	if finitePos(v) {
		return v
	}
	return nil
}

func nullNonNeg(v float64) any {
	if v >= 0 && !math.IsInf(v, 0) && !math.IsNaN(v) {
		return v
	}
	return nil
}

// UpsertIntlSecurities 写入证券主表；不合法的行（代码、市场格式不对）跳过，返回写入行数。
func (s *Store) UpsertIntlSecurities(ctx context.Context, items []IntlSecurity, now time.Time) (int, error) {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stamp := ts(now)
	// 同一批里重复的代码只保留最后一条：多行 VALUES 的一条 upsert 里不能出现同一主键两次（DuckDB 会报错）。
	last := make(map[string]int, len(items))
	for i, it := range items {
		if checkIntlKey(it.Market, it.Symbol) == nil {
			last[it.Market+"\x00"+it.Symbol] = i
		}
	}
	rows := make([][]any, 0, len(last))
	for i, it := range items {
		if j, ok := last[it.Market+"\x00"+it.Symbol]; !ok || j != i {
			continue
		}
		rows = append(rows, []any{it.Market, it.Symbol, strings.TrimSpace(it.Exchange), strings.TrimSpace(it.NameCN), strings.TrimSpace(it.NameEN),
			strings.TrimSpace(it.Type), strings.ToUpper(strings.TrimSpace(it.Currency)), max(it.Lot, 1), boolInt(it.Delisted), stamp})
	}
	if err := execChunked(ctx, tx, `INSERT INTO intl_security(market,symbol,exchange,name_cn,name_en,sec_type,currency,lot,delisted,updated_at) VALUES `,
		` ON CONFLICT(market,symbol) DO UPDATE SET exchange=excluded.exchange,
		name_cn=CASE WHEN excluded.name_cn<>'' THEN excluded.name_cn ELSE intl_security.name_cn END,
		name_en=CASE WHEN excluded.name_en<>'' THEN excluded.name_en ELSE intl_security.name_en END,
		sec_type=excluded.sec_type, currency=excluded.currency, lot=excluded.lot, delisted=excluded.delisted, updated_at=excluded.updated_at`,
		10, rows); err != nil {
		return 0, err
	}
	return len(rows), tx.Commit()
}

// intlChunk 是多行 VALUES 每条语句的行数（与 UpsertIndexBars 同量级，参数个数远低于 SQLite 上限）。
const intlChunk = 400

// execChunked 把 rows 按 intlChunk 行一条语句写入：prefix 以 "VALUES " 结尾，suffix 是 ON CONFLICT 子句。
// 一次一行地执行会在全局分析库写锁下做上万次往返，批量清单（约一万只）时明显拖慢其他写入。
func execChunked(ctx context.Context, tx *sql.Tx, prefix, suffix string, ncols int, rows [][]any) error {
	ph := "(" + strings.TrimSuffix(strings.Repeat("?,", ncols), ",") + ")"
	for start := 0; start < len(rows); start += intlChunk {
		end := min(start+intlChunk, len(rows))
		parts := make([]string, 0, end-start)
		args := make([]any, 0, (end-start)*ncols)
		for _, r := range rows[start:end] {
			parts = append(parts, ph)
			args = append(args, r...)
		}
		if _, err := tx.ExecContext(ctx, prefix+strings.Join(parts, ",")+suffix, args...); err != nil {
			return err
		}
	}
	return nil
}

const intlSecurityCols = `market,symbol,exchange,name_cn,name_en,sec_type,currency,lot,delisted,updated_at`

func scanIntlSecurity(sc interface{ Scan(...any) error }) (IntlSecurity, error) {
	var it IntlSecurity
	var delisted int
	err := sc.Scan(&it.Market, &it.Symbol, &it.Exchange, &it.NameCN, &it.NameEN, &it.Type, &it.Currency, &it.Lot, &delisted, &it.UpdatedAt)
	it.Delisted = delisted != 0
	return it, err
}

// IntlSecurity 读一只证券；没有记录时 found 为 false。
func (s *Store) IntlSecurity(ctx context.Context, market, symbol string) (IntlSecurity, bool, error) {
	it, err := scanIntlSecurity(s.duckRead.QueryRowContext(ctx, `SELECT `+intlSecurityCols+` FROM intl_security WHERE market=? AND symbol=?`, market, symbol))
	if err == sql.ErrNoRows {
		return IntlSecurity{}, false, nil
	}
	if err != nil {
		return IntlSecurity{}, false, err
	}
	return it, true, nil
}

// IntlSecurities 读一个市场的全部证券（按代码排序）。
func (s *Store) IntlSecurities(ctx context.Context, market string) ([]IntlSecurity, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT `+intlSecurityCols+` FROM intl_security WHERE market=? ORDER BY symbol`, market)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlSecurity{}
	for rows.Next() {
		it, err := scanIntlSecurity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// UpsertIntlBars 写入一只证券的日线（日期为交易所当地日期）。收盘价必须为有限正数、日期合法，否则跳过该行；
// 开高低缺失或不合法存 NULL；高低价做防御性夹紧（high ≥ max(open, close)、low ≤ min(open, close)）。返回写入行数。
func (s *Store) UpsertIntlBars(ctx context.Context, market, symbol, source string, bars []IntlBar) (int, error) {
	if err := checkIntlKey(market, symbol); err != nil {
		return 0, err
	}
	if source == "" {
		return 0, fmt.Errorf("intl: 缺少来源")
	}
	valid := make(map[string]IntlBar, len(bars))
	for _, b := range bars {
		if _, err := time.Parse(time.DateOnly, b.Date); err != nil || !finitePos(b.Close) {
			continue
		}
		valid[b.Date] = b
	}
	if len(valid) == 0 {
		return 0, nil
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows := make([][]any, 0, len(valid))
	for _, b := range valid {
		var open, high, low any
		if finitePos(b.High) && finitePos(b.Low) && b.High >= b.Low {
			o := b.Open
			if !finitePos(o) {
				o = b.Close
			} else {
				open = o
			}
			high, low = math.Max(b.High, math.Max(o, b.Close)), math.Min(b.Low, math.Min(o, b.Close))
		}
		rows = append(rows, []any{market, symbol, b.Date, open, high, low, b.Close, nullNonNeg(b.Volume), nullNonNeg(b.Amount), source})
	}
	if err := execChunked(ctx, tx, `INSERT INTO intl_bar(market,symbol,d,open,high,low,close,volume,amount,source) VALUES `,
		` ON CONFLICT(market,symbol,d) DO UPDATE SET open=excluded.open, high=excluded.high, low=excluded.low, close=excluded.close,
		volume=excluded.volume, amount=excluded.amount, source=excluded.source`, 10, rows); err != nil {
		return 0, err
	}
	return len(valid), tx.Commit()
}

// IntlBars 读一只证券 [from, to] 的日线（按日期升序）；from / to 为空表示不限。读时同样夹紧高低价。
func (s *Store) IntlBars(ctx context.Context, market, symbol, from, to string) ([]IntlBar, error) {
	return s.intlBars(ctx, market, symbol, from, to, false)
}

// IntlLastTwoBars 只读截至目标交易日的最后两根线，仍按日期升序返回。
func (s *Store) IntlLastTwoBars(ctx context.Context, market, symbol, to string) ([]IntlBar, error) {
	return s.intlBars(ctx, market, symbol, "", to, true)
}

func (s *Store) intlBars(ctx context.Context, market, symbol, from, to string, lastTwo bool) ([]IntlBar, error) {
	if to == "" {
		to = "9999-12-31"
	}
	query := `SELECT d,COALESCE(open,0),COALESCE(high,0),COALESCE(low,0),close,COALESCE(volume,0),COALESCE(amount,0),source
		FROM intl_bar WHERE market=? AND symbol=? AND d>=? AND d<=? ORDER BY d`
	if lastTwo {
		query += " DESC LIMIT 2"
	}
	rows, err := s.duckRead.QueryContext(ctx, query, market, symbol, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlBar{}
	for rows.Next() {
		var b IntlBar
		if err := rows.Scan(&b.Date, &b.Open, &b.High, &b.Low, &b.Close, &b.Volume, &b.Amount, &b.Source); err != nil {
			return nil, err
		}
		if b.High > 0 && b.Low > 0 {
			o := b.Open
			if o <= 0 {
				o = b.Close
			}
			b.High = math.Max(b.High, math.Max(o, b.Close))
			b.Low = math.Min(b.Low, math.Min(o, b.Close))
		}
		out = append(out, b)
	}
	if lastTwo {
		slices.Reverse(out)
	}
	return out, rows.Err()
}

// UpsertIntlActions 写入公司行动（拆股、现金分红）。日期不合法、拆股比例与分红都缺失的行跳过；返回写入行数。
func (s *Store) UpsertIntlActions(ctx context.Context, market, symbol, source string, actions []IntlAction) (int, error) {
	if err := checkIntlKey(market, symbol); err != nil {
		return 0, err
	}
	if source == "" {
		return 0, fmt.Errorf("intl: 缺少来源")
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO intl_action(market,symbol,ex_date,split_ratio,cash_div,source) VALUES(?,?,?,?,?,?)
		ON CONFLICT(market,symbol,ex_date) DO UPDATE SET split_ratio=excluded.split_ratio, cash_div=excluded.cash_div, source=excluded.source`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	valid := make(map[string]IntlAction, len(actions))
	for _, a := range actions {
		if _, err := time.Parse(time.DateOnly, a.ExDate); err != nil || (nullPos(a.SplitRatio) == nil && nullPos(a.CashDiv) == nil) {
			continue
		}
		valid[a.ExDate] = a
	}
	n := 0
	for _, a := range valid {
		split, div := nullPos(a.SplitRatio), nullPos(a.CashDiv)
		if _, err := stmt.ExecContext(ctx, market, symbol, a.ExDate, split, div, source); err != nil {
			return n, err
		}
		n++
	}
	return n, tx.Commit()
}

// IntlActions 读一只证券的公司行动（按除权日升序）。
func (s *Store) IntlActions(ctx context.Context, market, symbol string) ([]IntlAction, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT ex_date,COALESCE(split_ratio,0),COALESCE(cash_div,0),source FROM intl_action
		WHERE market=? AND symbol=? ORDER BY ex_date`, market, symbol)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlAction{}
	for rows.Next() {
		var a IntlAction
		if err := rows.Scan(&a.ExDate, &a.SplitRatio, &a.CashDiv, &a.Source); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type IntlPreviousClose struct {
	Close     float64
	HasAction bool
}

// IntlPreviousCloses 批量取上一开市日的不复权收盘和报价当日是否有公司行动。
func (s *Store) IntlPreviousCloses(ctx context.Context, market, prev, date string, symbols []string) (map[string]IntlPreviousClose, error) {
	out := make(map[string]IntlPreviousClose, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}
	args := []any{date, market, prev}
	for _, sym := range symbols {
		args = append(args, sym)
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.symbol,b.close,a.symbol IS NOT NULL FROM intl_bar b
		LEFT JOIN intl_action a ON a.market=b.market AND a.symbol=b.symbol AND a.ex_date=?
		WHERE b.market=? AND b.d=? AND b.symbol IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(symbols)), ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sym string
		var bar IntlPreviousClose
		if err := rows.Scan(&sym, &bar.Close, &bar.HasAction); err != nil {
			return nil, err
		}
		out[sym] = bar
	}
	return out, rows.Err()
}

// IntlLastBarDate 返回一只证券本地日线的最后日期（交易所当地日期）；没有日线时返回空串。
func (s *Store) IntlLastBarDate(ctx context.Context, market, symbol string) (string, error) {
	var d sql.NullString
	if err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(d) FROM intl_bar WHERE market=? AND symbol=?`, market, symbol).Scan(&d); err != nil {
		return "", err
	}
	return d.String, nil
}

// IntlSecuritiesBySymbols 按代码批量读证券主表（补名称、交易所用）；没有记录的代码不出现在结果里。
func (s *Store) IntlSecuritiesBySymbols(ctx context.Context, market string, symbols []string) (map[string]IntlSecurity, error) {
	out := make(map[string]IntlSecurity, len(symbols))
	for start := 0; start < len(symbols); start += intlChunk {
		chunk := symbols[start:min(start+intlChunk, len(symbols))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, market)
		for _, sym := range chunk {
			args = append(args, sym)
		}
		rows, err := s.duckRead.QueryContext(ctx, `SELECT `+intlSecurityCols+` FROM intl_security WHERE market=? AND symbol IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			it, err := scanIntlSecurity(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[it.Symbol] = it
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SearchIntlSecurities 在本地证券主表里按代码、中文名、英文名模糊搜索（不含已退市）：代码或中文名完全相同的排最前，代码或中文名前缀其次。
// 只用两种引擎都支持的写法（UPPER / LOWER / LIKE / CASE）。
func (s *Store) SearchIntlSecurities(ctx context.Context, market, q string, limit int) ([]IntlSecurity, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []IntlSecurity{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace
	upper, lower := strings.ToUpper(q), strings.ToLower(q)
	rows, err := s.duckRead.QueryContext(ctx, `SELECT `+intlSecurityCols+` FROM intl_security
		WHERE market=? AND delisted=0 AND (UPPER(symbol) LIKE ? ESCAPE '\' OR name_cn LIKE ? ESCAPE '\' OR LOWER(name_en) LIKE ? ESCAPE '\')
		ORDER BY CASE WHEN UPPER(symbol)=? OR name_cn=? THEN 0 WHEN UPPER(symbol) LIKE ? ESCAPE '\' OR name_cn LIKE ? ESCAPE '\' THEN 1 ELSE 2 END, LENGTH(symbol), symbol
		LIMIT ?`,
		market, esc(upper)+"%", "%"+esc(q)+"%", "%"+esc(lower)+"%", upper, q, esc(upper)+"%", esc(q)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlSecurity{}
	for rows.Next() {
		it, err := scanIntlSecurity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
