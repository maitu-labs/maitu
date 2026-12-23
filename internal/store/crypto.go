package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// SetCryptoSourceOrder 保存 crypto.sources 的优先顺序，供兼容读取接口选择首个有数据的来源。
func (s *Store) SetCryptoSourceOrder(sources []string) {
	s.cryptoSourceMu.Lock()
	s.cryptoSources = append([]string(nil), sources...)
	s.cryptoSourceMu.Unlock()
}

func (s *Store) cryptoSourceOrder() []string {
	s.cryptoSourceMu.RLock()
	defer s.cryptoSourceMu.RUnlock()
	return append([]string(nil), s.cryptoSources...)
}

// SetCryptoPerpSourceOrder 保存永续读取的交易所优先顺序（crypto.perp.venues）。
func (s *Store) SetCryptoPerpSourceOrder(sources []string) {
	s.cryptoSourceMu.Lock()
	s.cryptoPerpSources = append([]string(nil), sources...)
	s.cryptoSourceMu.Unlock()
}

func (s *Store) cryptoPerpSourceOrder() []string {
	s.cryptoSourceMu.RLock()
	defer s.cryptoSourceMu.RUnlock()
	return append([]string(nil), s.cryptoPerpSources...)
}

// SetCryptoPrimary 保存 X3 默认交易所（auto/okx/binance）；空值按 auto。
func (s *Store) SetCryptoPrimary(primary string) {
	if primary == "" {
		primary = "auto"
	}
	s.cryptoSourceMu.Lock()
	s.cryptoPrimary = primary
	s.cryptoSourceMu.Unlock()
}

func (s *Store) cryptoPrimaryVenue() string {
	s.cryptoSourceMu.RLock()
	defer s.cryptoSourceMu.RUnlock()
	return s.cryptoPrimary
}

// cryptoReadOrder 返回指定市场的读取优先顺序：primary 非 auto 且在列表中时移到首位。
// CryptoReadOrder 返回本地读取加密 K 线时的交易所优先顺序（spot / perp）。
func (s *Store) CryptoReadOrder(market string) []string { return s.cryptoReadOrder(market) }

func (s *Store) cryptoReadOrder(market string) []string {
	venues := s.cryptoSourceOrder()
	if market == "perp" {
		venues = s.cryptoPerpSourceOrder()
	}
	if p := s.cryptoPrimaryVenue(); p != "" && p != "auto" {
		if i := slices.Index(venues, p); i > 0 {
			venues = slices.Insert(slices.Delete(venues, i, i+1), 0, p)
		}
	}
	return venues
}

// SaveKlines 保留旧调用签名，写入现货数据并把 source 同时作为 venue。
func (s *Store) SaveKlines(ctx context.Context, symbol, interval, source string, ks []ds.Kline) error {
	return s.SaveKlinesMarket(ctx, source, "spot", symbol, interval, ks)
}

// SaveKlinesMarket 将一批 K 线写入指定交易所与市场，来源之间不会互相覆盖。
func (s *Store) SaveKlinesMarket(ctx context.Context, venue, market, symbol, interval string, ks []ds.Kline) error {
	if len(ks) == 0 {
		return nil
	}
	dedup := make([]ds.Kline, 0, len(ks))
	pos := make(map[int64]int, len(ks))
	for _, k := range ks {
		if idx, ok := pos[k.T]; ok {
			dedup[idx] = k
		} else {
			pos[k.T] = len(dedup)
			dedup = append(dedup, k)
		}
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const chunk = 400
	for i := 0; i < len(dedup); i += chunk {
		part := dedup[i:min(i+chunk, len(dedup))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO crypto_bar(venue,market,symbol,interval,t,open,high,low,close,volume,quote,source) VALUES `)
		args := make([]any, 0, len(part)*12)
		for j, k := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?)`)
			args = append(args, venue, market, symbol, interval, k.T, k.Open, k.High, k.Low, k.Close, k.Volume, k.Quote, venue)
		}
		sb.WriteString(` ON CONFLICT(venue,market,symbol,interval,t) DO UPDATE SET open=excluded.open, high=excluded.high, low=excluded.low, close=excluded.close,
			volume=excluded.volume, quote=excluded.quote, source=excluded.source`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CryptoBars 按交易所和市场读取 K 线。
func (s *Store) CryptoBars(ctx context.Context, venue, market, symbol, interval string, from, to int64) ([]ds.Kline, error) {
	if venue == "" || market == "" {
		return nil, errors.New("venue and market are required")
	}
	return s.queryKlines(ctx, `WHERE venue=? AND market=? AND symbol=? AND interval=? AND t>=? AND t<?`, []any{venue, market, symbol, interval, from, normalizeKlineTo(to)})
}

// CryptoBarsPreferred 按优先顺序选择首个有数据的来源，并返回实际交易所。
func (s *Store) CryptoBarsPreferred(ctx context.Context, venues []string, market, symbol, interval string, from, to int64) ([]ds.Kline, string, error) {
	if market == "" {
		market = "spot"
	}
	if len(venues) == 0 {
		venues = s.cryptoReadOrder(market)
	}
	bars, source, _, err := s.queryPreferredKlines(ctx, venues, market, symbol, interval, from, to)
	return bars, source, err
}

func normalizeKlineTo(to int64) int64 {
	if to == 0 {
		return 1 << 62
	}
	return to
}

func (s *Store) queryKlines(ctx context.Context, where string, args []any) ([]ds.Kline, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT t, open, high, low, close, volume, quote FROM crypto_bar `+where+` ORDER BY t`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ds.Kline{}
	for rows.Next() {
		var k ds.Kline
		if err := rows.Scan(&k.T, &k.Open, &k.High, &k.Low, &k.Close, &k.Volume, &k.Quote); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

type cryptoKlineWithVenue struct {
	venue string
	bar   ds.Kline
}

// queryPreferredKlines 合并多个交易所的时间序列。相同时间戳按 venues 的顺序选优，
// 这样兼容旧接口时仍保持历史拼接语义，同时不会因为首选交易所历史较旧而截断新数据。
func (s *Store) queryPreferredKlines(ctx context.Context, venues []string, market, symbol, interval string, from, to int64) ([]ds.Kline, string, []string, error) {
	where := `market=? AND symbol=? AND interval=? AND t>=? AND t<?`
	args := []any{market, symbol, interval, from, normalizeKlineTo(to)}
	if len(venues) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(venues)), ",")
		where += ` AND venue IN (` + placeholders + `)`
		for _, venue := range venues {
			args = append(args, venue)
		}
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue, t, open, high, low, close, volume, quote FROM crypto_bar WHERE `+where+` ORDER BY t`, args...)
	if err != nil {
		return nil, "", nil, err
	}
	defer rows.Close()
	priority := make(map[string]int, len(venues))
	for i, venue := range venues {
		if _, exists := priority[venue]; !exists {
			priority[venue] = i
		}
	}
	selected := make(map[int64]cryptoKlineWithVenue)
	for rows.Next() {
		var item cryptoKlineWithVenue
		if err := rows.Scan(&item.venue, &item.bar.T, &item.bar.Open, &item.bar.High, &item.bar.Low, &item.bar.Close, &item.bar.Volume, &item.bar.Quote); err != nil {
			return nil, "", nil, err
		}
		old, exists := selected[item.bar.T]
		if !exists || preferredVenue(item.venue, old.venue, priority) {
			selected[item.bar.T] = item
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", nil, err
	}
	merged := make([]cryptoKlineWithVenue, 0, len(selected))
	for _, item := range selected {
		merged = append(merged, item)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].bar.T < merged[j].bar.T })
	result := make([]ds.Kline, len(merged))
	sourcesSet := make(map[string]struct{}, len(merged))
	for i, item := range merged {
		result[i] = item.bar
		sourcesSet[item.venue] = struct{}{}
	}
	sources := make([]string, 0, len(sourcesSet))
	for _, venue := range venues {
		if _, ok := sourcesSet[venue]; ok {
			sources = append(sources, venue)
			delete(sourcesSet, venue)
		}
	}
	for venue := range sourcesSet {
		sources = append(sources, venue)
	}
	latestSource := ""
	if len(merged) > 0 {
		latestSource = merged[len(merged)-1].venue
	}
	return result, latestSource, sources, nil
}

func preferredVenue(candidate, current string, priority map[string]int) bool {
	candidatePriority, candidateKnown := priority[candidate]
	currentPriority, currentKnown := priority[current]
	if candidateKnown != currentKnown {
		return candidateKnown
	}
	if candidateKnown {
		return candidatePriority < currentPriority
	}
	return candidate < current
}

// Klines 保持旧接口，默认按配置顺序选择首个有数据的来源。
func (s *Store) Klines(ctx context.Context, symbol, interval string, from, to int64) ([]ds.Kline, error) {
	bars, _, err := s.CryptoBarsPreferred(ctx, nil, "spot", symbol, interval, from, to)
	return bars, err
}

// KlinesBeforeWithSource 是带实际来源的兼容读取接口。
func (s *Store) KlinesBeforeWithSource(ctx context.Context, symbol, interval string, to int64, limit int) ([]ds.Kline, string, error) {
	return s.KlinesBeforeMarketWithSource(ctx, "spot", symbol, interval, to, limit)
}

// KlinesBeforeMarketWithSource 是带市场维度（spot/perp）与实际来源的兼容读取接口。
func (s *Store) KlinesBeforeMarketWithSource(ctx context.Context, market, symbol, interval string, to int64, limit int) ([]ds.Kline, string, error) {
	return s.klinesBefore(ctx, s.cryptoReadOrder(market), market, symbol, interval, to, limit)
}

// KlinesBeforeVenue 只读指定交易所的 K 线（X3 单一交易所读取）：venues 只传一个元素，
// 不回退其他交易所，也不用其他交易所的数据补缺口。
func (s *Store) KlinesBeforeVenue(ctx context.Context, venue, market, symbol, interval string, to int64, limit int) ([]ds.Kline, error) {
	bars, _, err := s.klinesBefore(ctx, []string{venue}, market, symbol, interval, to, limit)
	return bars, err
}

func (s *Store) klinesBefore(ctx context.Context, venues []string, market, symbol, interval string, to int64, limit int) ([]ds.Kline, string, error) {
	if limit <= 0 {
		return []ds.Kline{}, "", nil
	}
	upper := to
	d, ok := ds.KlineIntervals[interval]
	if !ok {
		return nil, "", errors.New("unsupported interval")
	}
	if upper == 0 {
		var maxT sql.NullInt64
		args := []any{market, symbol, interval}
		where := `market=? AND symbol=? AND interval=?`
		if len(venues) > 0 {
			ph := strings.TrimSuffix(strings.Repeat("?,", len(venues)), ",")
			where += ` AND venue IN (` + ph + `)`
			for _, venue := range venues {
				args = append(args, venue)
			}
		}
		if err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_bar WHERE `+where, args...).Scan(&maxT); err != nil {
			return nil, "", err
		}
		upper = maxT.Int64
	}
	if upper == 0 {
		return []ds.Kline{}, "", nil
	}
	queryTo := upper
	if to == 0 {
		queryTo += d.Milliseconds()
	}
	windowBars := limit + 4
	var bars []ds.Kline
	var source string
	for attempt := 0; attempt < 3; attempt++ {
		from := upper - int64(windowBars)*d.Milliseconds()
		if from < 0 {
			from = 0
		}
		var err error
		bars, source, _, err = s.queryPreferredKlines(ctx, venues, market, symbol, interval, from, queryTo)
		if err != nil {
			return nil, "", err
		}
		if len(bars) >= limit+1 || from == 0 {
			break
		}
		windowBars *= 2
	}
	if len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	return bars, source, nil
}

func (s *Store) KlinesBefore(ctx context.Context, symbol, interval string, to int64, limit int) ([]ds.Kline, error) {
	bars, _, err := s.KlinesBeforeWithSource(ctx, symbol, interval, to, limit)
	return bars, err
}

func (s *Store) KlineLastForVenue(ctx context.Context, venue, market, symbol, interval string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_bar WHERE venue=? AND market=? AND symbol=? AND interval=?`, venue, market, symbol, interval).Scan(&t)
	return t.Int64, err
}

func (s *Store) KlineLast(ctx context.Context, symbol, interval string) (int64, error) {
	return s.KlineLastMarket(ctx, "spot", symbol, interval)
}

// KlineLastMarket 返回指定市场（spot/perp）最新一根 K 线的时间。
func (s *Store) KlineLastMarket(ctx context.Context, market, symbol, interval string) (int64, error) {
	venues := s.cryptoReadOrder(market)
	args := []any{market, symbol, interval}
	where := `market=? AND symbol=? AND interval=?`
	if len(venues) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(venues)), ",")
		where += ` AND venue IN (` + ph + `)`
		for _, venue := range venues {
			args = append(args, venue)
		}
	}
	var maxT sql.NullInt64
	if err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_bar WHERE `+where, args...).Scan(&maxT); err != nil {
		return 0, err
	}
	return maxT.Int64, nil
}

type KlineCoverage struct {
	Venue    string `json:"venue"`
	Market   string `json:"market"`
	Symbol   string `json:"symbol"`
	Interval string `json:"interval"`
	First    int64  `json:"first"`
	Last     int64  `json:"last"`
	Count    int    `json:"count"`
	Source   string `json:"source"`
}

func (s *Store) KlineCoverages(ctx context.Context) ([]KlineCoverage, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue, market, symbol, interval, MIN(t), MAX(t), COUNT(*), MAX(source)
		FROM crypto_bar GROUP BY venue, market, symbol, interval ORDER BY venue, market, symbol, interval`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KlineCoverage{}
	for rows.Next() {
		var c KlineCoverage
		if err := rows.Scan(&c.Venue, &c.Market, &c.Symbol, &c.Interval, &c.First, &c.Last, &c.Count, &c.Source); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
