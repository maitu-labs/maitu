package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

// V8 首页行情：市场一行带的 6 个指数与“我的今天”的自选、持仓，都用腾讯批量报价（一次请求、每批 ≤80 只）。
// 键一律带交易所前缀（sh000001 是上证指数，sz000001 是平安银行），不按六位代码猜市场。
// V9b 行情引擎合入后改为委托给新引擎。

// homeIndex 是首页一行带的一个指数。
type homeIndex struct {
	Key  string // 腾讯键：交易所前缀 + 代码
	Code string
	Name string
}

var homeIndices = []homeIndex{
	{"sh000001", "000001", "上证指数"},
	{"sz399001", "399001", "深证成指"},
	{"sz399006", "399006", "创业板指"},
	{"sh000300", "000300", "沪深300"},
	{"sh000688", "000688", "科创50"},
	{"bj899050", "899050", "北证50"},
}

// tencentKey 返回场内证券的腾讯键（北交所 bj，沪 sh，深 sz）；无法判断时返回 ""。
func tencentKey(code string) string {
	if ds.IsBeijingShare(code) {
		return "bj" + code
	}
	if p := ds.MarketPrefix(code); p != "" {
		return p + code
	}
	return ""
}

// keyedQuote 是一次批量请求里的一项：腾讯键 → 证券类别与代码。
type keyedQuote struct {
	Key  string
	Kind string
	Code string
}

// fetchTencentKeyed 按显式腾讯键批量取报价，返回 腾讯键 → 报价。每批最多 80 只（与 V9a 的建议一致），
// 解析出 0 条视为失败（不把空结果当成功）。
func (p *tdxIntradayPool) fetchTencentKeyed(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
	out := make(map[string]LiveQuote, len(items))
	var lastErr error
	for start := 0; start < len(items); start += 80 {
		batch := items[start:min(start+80, len(items))]
		keys := make([]string, 0, len(batch))
		lookup := make(map[string]keyedQuote, len(batch))
		for _, it := range batch {
			if it.Key == "" {
				continue
			}
			keys = append(keys, it.Key)
			lookup[it.Key] = it
		}
		if len(keys) == 0 {
			continue
		}
		body, err := ds.GetBodyOnce(ctx, p.http, "https://qt.gtimg.cn/q="+strings.Join(keys, ","), nil)
		if err != nil {
			lastErr = err
			continue
		}
		got := parseTencentKeyed(string(body), lookup, now)
		if len(got) == 0 {
			lastErr = errors.New("腾讯批量报价解析为空")
			continue
		}
		for k, q := range got {
			out[k] = q
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}

// parseTencentKeyed 解析腾讯批量响应（每行形如 v_sh600519="…";），键去掉 v_ 前缀与末尾等号。
func parseTencentKeyed(body string, lookup map[string]keyedQuote, now time.Time) map[string]LiveQuote {
	out := map[string]LiveQuote{}
	for _, line := range strings.Split(body, ";") {
		start := strings.IndexByte(line, '"')
		end := strings.LastIndexByte(line, '"')
		if start < 0 || end <= start {
			continue
		}
		key := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line[:start]), "v_")), "=")
		it, ok := lookup[key]
		if !ok {
			continue
		}
		if q, err := parseTencentQuote(it.Kind, it.Code, line[start:end+1], now); err == nil {
			out[key] = q
		}
	}
	return out
}

// homeIndexQuote 是一行带里一个指数的报价与日内迷你线（服务端每分钟采一点，重启后从头累积）。
type homeIndexQuote struct {
	Code     string    `json:"code"`
	Name     string    `json:"name"`
	Price    float64   `json:"price"`
	PreClose float64   `json:"preClose"`
	Pct      float64   `json:"pct"`    // 小数
	Amount   float64   `json:"amount"` // 元（指数成交额）
	Time     string    `json:"time"`
	Spark    []float64 `json:"spark"` // 当天每分钟一点（最多 241 点）
}

// homeIndexState 缓存指数报价（3 秒内复用）与当天的迷你线采样。
type homeIndexState struct {
	mu      sync.Mutex
	at      time.Time
	quotes  map[string]homeIndexQuote
	day     string
	spark   map[string][]float64
	sparkAt map[string]int // 最近一次采样的分钟数
	err     string
	fetchMu sync.Mutex
}

// indexQuotes 返回 6 个指数的最新报价（maxAge 内复用缓存）。失败时返回旧缓存与错误原因。
func (s *Server) indexQuotes(ctx context.Context, maxAge time.Duration) ([]homeIndexQuote, time.Time, string) {
	st := &s.homeIdx
	st.fetchMu.Lock()
	defer st.fetchMu.Unlock()
	st.mu.Lock()
	fresh := st.quotes != nil && s.now().Sub(st.at) < maxAge
	st.mu.Unlock()
	if !fresh {
		items := make([]keyedQuote, 0, len(homeIndices))
		for _, idx := range homeIndices {
			items = append(items, keyedQuote{Key: idx.Key, Kind: store.SecStock, Code: idx.Code})
		}
		reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		now := s.now()
		got, err := s.fetchKeyed(reqCtx, items, now)
		cancel()
		st.mu.Lock()
		if err != nil {
			st.err = "指数报价暂时取不到（实时行情）：" + err.Error()
		} else {
			st.err = ""
			st.at = now
			st.recordLocked(got, now)
		}
		st.mu.Unlock()
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]homeIndexQuote, 0, len(homeIndices))
	for _, idx := range homeIndices {
		q, ok := st.quotes[idx.Key]
		if !ok {
			q = homeIndexQuote{Code: idx.Code, Name: idx.Name}
		}
		q.Spark = append([]float64(nil), st.spark[idx.Key]...)
		out = append(out, q)
	}
	return out, st.at, st.err
}

func (st *homeIndexState) recordLocked(got map[string]LiveQuote, now time.Time) {
	if st.quotes == nil {
		st.quotes = map[string]homeIndexQuote{}
	}
	local := now.In(ds.Shanghai)
	day := local.Format(time.DateOnly)
	if st.day != day {
		st.day, st.spark, st.sparkAt = day, map[string][]float64{}, map[string]int{}
	}
	minute := local.Hour()*60 + local.Minute()
	inSession := (minute >= 9*60+30 && minute <= 11*60+30) || (minute >= 13*60 && minute <= 15*60)
	for _, idx := range homeIndices {
		q, ok := got[idx.Key]
		if !ok {
			continue
		}
		pct := 0.0
		if q.PreClose > 0 {
			pct = q.Price/q.PreClose - 1
		}
		st.quotes[idx.Key] = homeIndexQuote{Code: idx.Code, Name: idx.Name, Price: q.Price, PreClose: q.PreClose, Pct: pct, Amount: q.Amount, Time: q.Time}
		// 迷你线只记今天连续竞价的分钟点：盘前拿到的是上一交易日收盘，不画。
		if inSession && q.Date == day {
			if last, seen := st.sparkAt[idx.Key]; seen && last == minute {
				pts := st.spark[idx.Key]
				pts[len(pts)-1] = q.Price
			} else {
				st.spark[idx.Key] = append(st.spark[idx.Key], q.Price)
				st.sparkAt[idx.Key] = minute
			}
		}
	}
}

// liveQuotesFor 批量取一组场内证券的实时报价（"kind:code" → 报价），供“我的今天”和值得关注使用。
// 场外基金没有盘中报价，跳过。
func (s *Server) liveQuotesFor(ctx context.Context, secs []store.Security) (map[string]LiveQuote, error) {
	items := make([]keyedQuote, 0, len(secs))
	seen := map[string]bool{}
	for _, sec := range secs {
		if sec.Kind == store.SecOFund {
			continue
		}
		key := tencentKey(sec.Code)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, keyedQuote{Key: key, Kind: sec.Kind, Code: sec.Code})
	}
	if len(items) == 0 {
		return map[string]LiveQuote{}, nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	got, err := s.fetchKeyed(reqCtx, items, s.now())
	if err != nil {
		return nil, fmt.Errorf("实时报价：%w", err)
	}
	out := make(map[string]LiveQuote, len(got))
	for _, it := range items {
		if q, ok := got[it.Key]; ok {
			out[it.Kind+":"+it.Code] = q
		}
	}
	return out, nil
}

// homeKeyedHold：首页指数与“我的今天”的证券在引擎里持有多久（首页每 3 秒续期，没人看首页 1 分钟后停止轮询）。
const homeKeyedHold = time.Minute

// engineKeyed 经 V9b 行情引擎取报价：把这些证券并入引擎的列表快照（与看盘页订阅合成同一批请求，通达信主、腾讯备），
// 交易时段用 6 秒内的快照，非交易时段用引擎取到的首帧（带交易所时间）。返回 腾讯键 → 报价，与腾讯直取同口径。
func (s *Server) engineKeyed(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
	indexKey := make(map[string]bool, len(homeIndices))
	for _, idx := range homeIndices {
		indexKey[idx.Key] = true
	}
	keys := make([]quote.Key, 0, len(items))
	byKey := make(map[quote.Key]string, len(items))
	for _, it := range items {
		k, ok := quote.ParseKey(it.Kind, it.Code)
		if indexKey[it.Key] {
			k, ok = quote.ParseKey(quote.KindIndex, it.Key)
		}
		if !ok {
			continue
		}
		keys = append(keys, k)
		byKey[k] = it.Key
	}
	if len(keys) == 0 {
		return map[string]LiveQuote{}, nil
	}
	s.quoteEngine.Hold(keys, homeKeyedHold)
	maxAge := time.Duration(0)
	if isCNTradingSession(now) {
		maxAge = 6 * time.Second
	}
	got, err := s.quoteEngine.Quotes(ctx, keys, maxAge)
	if err != nil {
		return nil, err
	}
	out := make(map[string]LiveQuote, len(got))
	for k, q := range got {
		if q.Suspect {
			// 报价待核（价格偏离本地收盘过大）：不带价格，调用方不拿它算涨跌；PreClose 是本地收盘，可用于按收盘估值
			out[byKey[k]] = LiveQuote{Kind: q.Kind, Code: q.Code, Name: q.Name, PreClose: q.PreClose, Date: q.Date, Time: q.Time, Trading: q.Trading, Suspect: true}
			continue
		}
		if !(q.Price > 0) {
			continue
		}
		out[byKey[k]] = liveQuoteFromEngine(q)
	}
	return out, nil
}

// liveQuoteFromEngine 把引擎快照转成 LiveQuote（字段同名同口径）。
func liveQuoteFromEngine(q quote.Quote) LiveQuote {
	out := LiveQuote{Kind: q.Kind, Code: q.Code, Name: q.Name, Price: q.Price, PreClose: q.PreClose, Open: q.Open, High: q.High, Low: q.Low,
		Change: q.Change, ChangePct: q.ChangePct, Volume: q.Volume, Amount: q.Amount, Date: q.Date, Time: q.Time, ExchangeTime: q.ExchangeTime, Trading: q.Trading, Halted: q.Halted, Source: q.Source}
	for _, l := range q.Bids {
		out.Bids = append(out.Bids, QuoteLevel{Price: l.Price, Vol: l.Vol})
	}
	for _, l := range q.Asks {
		out.Asks = append(out.Asks, QuoteLevel{Price: l.Price, Vol: l.Vol})
	}
	return out
}
