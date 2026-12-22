package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/datasource/tencent"
	"market-thermometer/internal/job"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

// IntradayBar 是 A 股 / 场内 ETF 分钟级 K 线的一根。
type IntradayBar struct {
	T     int64   `json:"t"`     // Unix 秒（UTC，对应北京时间该根 K 线时刻）
	Label string  `json:"label"` // YYYY-MM-DD HH:MM（北京时间）
	O     float64 `json:"o"`
	H     float64 `json:"h"`
	L     float64 `json:"l"`
	C     float64 `json:"c"`
	V     float64 `json:"v"` // 股
}

// QuoteLevel 是五档盘口的一档。
type QuoteLevel struct {
	Price float64 `json:"price"`
	Vol   int64   `json:"vol"` // 手
}

// LiveQuote 是单只 A 股 / 场内 ETF 的盘中实时行情快照。
type LiveQuote struct {
	Kind      string  `json:"kind"`
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Price     float64 `json:"price"`
	PreClose  float64 `json:"preClose"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Change    float64 `json:"change"`
	ChangePct float64 `json:"changePct"`
	Volume    float64 `json:"volume"` // 股
	Amount    float64 `json:"amount"` // 元
	Date      string  `json:"date"`   // YYYY-MM-DD
	Time      string  `json:"time"`   // YYYY-MM-DD HH:MM:SS
	Trading   bool    `json:"trading"`
	Source    string  `json:"source"`
	// Suspect：行情引擎判定报价待核（各源价格都偏离本地收盘过大），Price 为 0、PreClose 为本地收盘。
	Suspect bool `json:"suspect,omitempty"`
	// Halted：停牌（与 quote.Quote.Halted 同口径）。
	Halted bool         `json:"halted,omitempty"`
	Bids   []QuoteLevel `json:"bids,omitempty"`
	Asks   []QuoteLevel `json:"asks,omitempty"`
}

func (q LiveQuote) AlertSample() (float64, float64, time.Time, bool) {
	at, err := time.ParseInLocation("2006-01-02 15:04:05", q.Time, ds.Shanghai)
	change := q.ChangePct
	if q.PreClose <= 0 {
		change = math.NaN()
	}
	return q.Price, change, at, q.Trading && err == nil && !q.Halted
}

// idleIntraday 是一条归还的连接与归还时刻。
type idleIntraday struct {
	c  *gotdx.Client
	at time.Time
}

// tdxIntradayPool 管理当前 Web 服务的分钟行情与盘口连接。
type tdxIntradayPool struct {
	mu     sync.Mutex
	closed bool
	idle   []idleIntraday // 按归还时间升序
	http   *http.Client
}

func newTDXIntradayPool() *tdxIntradayPool {
	return &tdxIntradayPool{http: &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{Proxy: nil}}}
}

func (p *tdxIntradayPool) borrow() (*gotdx.Client, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("分钟行情服务已关闭")
	}
	p.mu.Unlock()
	if c := p.takeIdle(time.Now()); c != nil {
		return c, nil
	}
	hosts := append([]string(nil), gotdx.MainHostAddresses()...)
	if len(hosts) == 0 {
		return nil, fmt.Errorf("无可用通达信行情服务器")
	}
	rand.Shuffle(len(hosts), func(i, j int) { hosts[i], hosts[j] = hosts[j], hosts[i] })
	c := gotdx.New(gotdx.WithTCPAddress(hosts[0]), gotdx.WithTCPAddressPool(hosts[1:]...), gotdx.WithTimeoutSec(6))
	if _, err := c.Connect(); err != nil {
		_ = c.Disconnect()
		return nil, err
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		_ = c.Disconnect()
		return nil, errors.New("分钟行情服务已关闭")
	}
	return c, nil
}

// takeIdle 取最近归还的一条空闲连接，没有时返回 nil。闲置超过 tdx.MaxIdleReuse 的一并断开丢掉：
// 主站会断开空闲一分钟左右的连接，隔一会儿再点一只股票时用它，第一次必失败。
func (p *tdxIntradayPool) takeIdle(now time.Time) *gotdx.Client {
	p.mu.Lock()
	fresh := slices.IndexFunc(p.idle, func(x idleIntraday) bool { return now.Sub(x.at) <= tdx.MaxIdleReuse })
	if fresh < 0 {
		fresh = len(p.idle)
	}
	stale := slices.Clone(p.idle[:fresh])
	p.idle = slices.Delete(p.idle, 0, fresh)
	var c *gotdx.Client
	if n := len(p.idle); n > 0 {
		c = p.idle[n-1].c
		p.idle = slices.Delete(p.idle, n-1, n)
	}
	p.mu.Unlock()
	for _, x := range stale {
		_ = x.c.Disconnect()
	}
	return c
}

func (p *tdxIntradayPool) release(c *gotdx.Client, err error) {
	p.mu.Lock()
	if err == nil && !p.closed && len(p.idle) < 3 {
		p.idle = append(p.idle, idleIntraday{c, time.Now()})
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	_ = c.Disconnect()
}

// recordHealth 把通达信分钟线 / 盘口请求计入数据源健康（主机 tdx）；服务关闭导致的失败不计入。
func (p *tdxIntradayPool) recordHealth(started time.Time, err error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return
	}
	ds.RecordTCPHealth(context.Background(), ds.TDXHealthHost, started, err)
}

func (p *tdxIntradayPool) close() {
	p.mu.Lock()
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, x := range idle {
		_ = x.c.Disconnect()
	}
	p.http.CloseIdleConnections()
}

func tdxMarket(code string) uint8 {
	if ds.MarketPrefix(code) == "sh" {
		return types.MarketSH.Uint8()
	}
	return types.MarketSZ.Uint8()
}

func isCNTradingSession(now time.Time) bool { return ds.InCNTradingSession(now) }

var intradayCategories = map[string]struct {
	tdxCat uint16
	qqKey  string
}{
	"1m":  {types.KLINE_TYPE_1MIN, "m1"},
	"5m":  {types.KLINE_TYPE_5MIN, "m5"},
	"15m": {types.KLINE_TYPE_15MIN, "m15"},
	"30m": {types.KLINE_TYPE_30MIN, "m30"},
	"60m": {types.KLINE_TYPE_1HOUR, "m60"},
}

// securityQuote 返回单只 A 股 / 场内 ETF 的盘中实时行情（腾讯实时快照优先，失败回退通达信 TCP 盘口）。
func (s *Server) securityQuote(w http.ResponseWriter, r *http.Request) {
	kind, code := r.PathValue("kind"), r.PathValue("code")
	if (kind != store.SecStock && kind != store.SecFund) || !reFundCode.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "仅支持 6 位股票或场内基金代码")
		return
	}
	if q, ok := s.engineQuote(kind, code); ok { // V9b：引擎里 5 秒内的快照直接返回（断线兜底轮询不再打上游）
		writeJSON(w, http.StatusOK, q)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	// 引擎在：经引擎取（同一套主备源与价格护栏），不直接打上游，避免绕过护栏把错价（如单位错）交给页面
	if s.quoteEngine != nil {
		if k, ok := quote.ParseKey(kind, code); ok {
			if got, err := s.quoteEngine.Quotes(ctx, []quote.Key{k}, 5*time.Second); err == nil {
				if q, ok := got[k]; ok {
					if q.Name == "" {
						q.Name = s.secName(ctx, kind, code)
					}
					writeJSON(w, http.StatusOK, q)
					return
				}
			}
		}
	}
	// 注意：走到这里说明引擎没开，或引擎这一轮取不到这只证券（主备源都失败或没返回它）。下面是直连上游的旧链路，
	// 只做了价格单位换算（quote.TDXQuotePrice），没有过价格护栏（quote.SanePrice），拿到的价格未与本地收盘核对。
	q, err := s.loadSecurityQuote(ctx, kind, code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "实时行情获取失败")
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) loadSecurityQuote(ctx context.Context, kind, code string) (LiveQuote, error) {
	q, err := s.intraday.fetchTencentQuote(ctx, kind, code, s.now())
	if err != nil && ctx.Err() == nil {
		q, err = s.intraday.fetchTDXQuote(kind, code, s.now())
	}
	if err != nil {
		return LiveQuote{}, err
	}
	if q.Name == "" {
		q.Name = s.secName(ctx, kind, code)
	}
	return q, nil
}

// securityIntraday 返回单只 A 股 / 场内 ETF 的分钟级 K 线（1m/5m/15m/30m/60m），
// 支持 offset 向左无限翻页（通达信 TCP 优先，支持多页历史回溯；不可达时回退腾讯 mkline）。
func (s *Server) securityIntraday(w http.ResponseWriter, r *http.Request) {
	kind, code := r.PathValue("kind"), r.PathValue("code")
	if (kind != store.SecStock && kind != store.SecFund) || !reFundCode.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "仅支持 6 位股票或场内基金代码")
		return
	}
	iv := r.URL.Query().Get("interval")
	if iv == "" {
		iv = "5m"
	}
	spec, ok := intradayCategories[iv]
	if !ok {
		writeErr(w, http.StatusBadRequest, "不支持的分钟周期（支持 1m/5m/15m/30m/60m）")
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 400 {
		limit = 320
	}

	bars, src, hasMore, err := s.intraday.fetchTDXIntraday(code, spec.tdxCat, offset, limit)
	if err != nil && offset == 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		bars, err = s.intraday.fetchTencentIntraday(ctx, code, spec.qqKey, limit)
		cancel()
		src = "tencent"
		hasMore = false
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "分钟 K 线获取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":       kind,
		"code":       code,
		"interval":   iv,
		"source":     src,
		"offset":     offset,
		"nextOffset": offset + len(bars),
		"hasMore":    hasMore,
		"trading":    isCNTradingSession(s.now()),
		"bars":       bars,
	})
}

func (p *tdxIntradayPool) fetchTDXIntraday(code string, cat uint16, offset, limit int) ([]IntradayBar, string, bool, error) {
	if offset > 60000 {
		return []IntradayBar{}, "tdx", false, nil
	}
	started := time.Now()
	c, err := p.borrow()
	if err != nil {
		p.recordHealth(started, err)
		return nil, "", false, err
	}
	reply, err := c.GetKLine(cat, tdxMarket(code), code, uint16(offset), uint16(limit), 1, types.AdjustNone)
	p.release(c, err)
	p.recordHealth(started, err)
	if err != nil {
		return nil, "", false, err
	}
	raw := reply.List
	if len(raw) == 0 {
		return []IntradayBar{}, "tdx", false, nil
	}
	sort.SliceStable(raw, func(i, j int) bool { return raw[i].DateTime.Before(raw[j].DateTime) })
	out := make([]IntradayBar, 0, len(raw))
	for _, b := range raw {
		if b.Close <= 0 {
			continue
		}
		// gotdx 解析的时间字段按上海墙钟时间组装，统一挂 Asia/Shanghai 时区
		dt := time.Date(b.DateTime.Year(), b.DateTime.Month(), b.DateTime.Day(), b.DateTime.Hour(), b.DateTime.Minute(), 0, 0, ds.Shanghai)
		tUnix := dt.Unix()
		if len(out) > 0 && tUnix <= out[len(out)-1].T {
			continue
		}
		out = append(out, IntradayBar{
			T:     tUnix,
			Label: dt.Format("2006-01-02 15:04"),
			O:     b.Open,
			H:     b.High,
			L:     b.Low,
			C:     b.Close,
			V:     b.Vol,
		})
	}
	hasMore := len(raw) >= limit
	return out, "tdx", hasMore, nil
}

func (p *tdxIntradayPool) fetchTencentIntraday(ctx context.Context, code, qqKey string, limit int) ([]IntradayBar, error) {
	prefix := ds.MarketPrefix(code)
	if prefix == "" {
		return nil, fmt.Errorf("无效代码 %s", code)
	}
	u := fmt.Sprintf("https://ifzq.gtimg.cn/appstock/app/kline/mkline?param=%s,%s,,%d", prefix+code, qqKey, limit)
	body, err := ds.GetBodyOnce(ctx, p.http, u, nil)
	if err != nil {
		return nil, err
	}
	return parseTencentMinute(body, prefix+code, qqKey)
}

// parseTencentMinute 解析腾讯 mkline 分钟线；成交量按 tencent.VolumeToShares 统一换算为股
// （科创板 688/689 腾讯原样返回股，其余为手，P10-A1）。
func parseTencentMinute(body []byte, key, qqKey string) ([]IntradayBar, error) {
	var resp struct {
		Code int                                   `json:"code"`
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	rawBars, ok := resp.Data[key][qqKey]
	if !ok {
		return []IntradayBar{}, nil
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal(rawBars, &rows); err != nil {
		return nil, err
	}
	out := make([]IntradayBar, 0, len(rows))
	for _, row := range rows {
		if len(row) < 6 {
			continue
		}
		var tsStr, oStr, cStr, hStr, lStr, vStr string
		if json.Unmarshal(row[0], &tsStr) != nil || json.Unmarshal(row[1], &oStr) != nil ||
			json.Unmarshal(row[2], &cStr) != nil || json.Unmarshal(row[3], &hStr) != nil ||
			json.Unmarshal(row[4], &lStr) != nil || json.Unmarshal(row[5], &vStr) != nil {
			continue
		}
		dt, err := time.ParseInLocation("200601021504", tsStr, ds.Shanghai)
		if err != nil {
			continue
		}
		o, _ := strconv.ParseFloat(oStr, 64)
		c, _ := strconv.ParseFloat(cStr, 64)
		h, _ := strconv.ParseFloat(hStr, 64)
		l, _ := strconv.ParseFloat(lStr, 64)
		v, _ := strconv.ParseFloat(vStr, 64)
		if c <= 0 {
			continue
		}
		tUnix := dt.Unix()
		if len(out) > 0 && tUnix <= out[len(out)-1].T {
			continue
		}
		out = append(out, IntradayBar{
			T:     tUnix,
			Label: dt.Format("2006-01-02 15:04"),
			O:     o,
			H:     h,
			L:     l,
			C:     c,
			V:     tencent.VolumeToShares(key, v),
		})
	}
	return out, nil
}

func (p *tdxIntradayPool) fetchTencentQuote(ctx context.Context, kind, code string, now time.Time) (LiveQuote, error) {
	prefix := ds.MarketPrefix(code)
	if prefix == "" {
		return LiveQuote{}, fmt.Errorf("无效代码 %s", code)
	}
	// s_ 接口不含五档，q= 返回完整字段；使用 utf8 参数避免 GBK 转码依赖
	u := fmt.Sprintf("https://qt.gtimg.cn/q=%s%s", prefix, code)
	body, err := ds.GetBodyOnce(ctx, p.http, u, nil)
	if err != nil {
		return LiveQuote{}, err
	}
	return parseTencentQuote(kind, code, string(body), now)
}

func parseTencentQuote(kind, code, text string, now time.Time) (LiveQuote, error) {
	start := strings.IndexByte(text, '"')
	end := strings.LastIndexByte(text, '"')
	if start < 0 || end <= start+1 {
		return LiveQuote{}, fmt.Errorf("腾讯报价返回为空")
	}
	f := strings.Split(text[start+1:end], "~")
	if len(f) < 38 {
		return LiveQuote{}, fmt.Errorf("腾讯报价字段不足（%d）", len(f))
	}
	pf := func(i int) float64 {
		if i >= len(f) {
			return 0
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		return v
	}
	pi := func(i int) int64 {
		if i >= len(f) {
			return 0
		}
		v, _ := strconv.ParseInt(strings.TrimSpace(f[i]), 10, 64)
		return v
	}
	price, preClose, open := pf(3), pf(4), pf(5)
	high, low := pf(33), pf(34)
	if price <= 0 {
		price = preClose
	}
	if price <= 0 {
		return LiveQuote{}, fmt.Errorf("暂无有效实时报价")
	}
	change := pf(31)
	changePct := pf(32) / 100
	if preClose > 0 && change == 0 && price != preClose {
		change = price - preClose
		changePct = change / preClose
	}
	// f[30]: 20261130161448
	tsRaw := strings.TrimSpace(f[30])
	dateStr, timeStr := now.In(ds.Shanghai).Format("2006-01-02"), now.In(ds.Shanghai).Format("2006-01-02 15:04:05")
	if dt, perr := time.ParseInLocation("20060102150405", tsRaw, ds.Shanghai); perr == nil {
		dateStr = dt.Format("2006-01-02")
		timeStr = dt.Format("2006-01-02 15:04:05")
	}
	// 成交额（f[37] 单位为万元；f[35] 为 price/vol/amount 元）
	amount := pf(37) * 1e4
	if parts := strings.Split(f[35], "/"); len(parts) == 3 {
		if a, aerr := strconv.ParseFloat(parts[2], 64); aerr == nil && a > 0 {
			amount = a
		}
	}
	var bids, asks []QuoteLevel
	for i := range 5 {
		if bp, bv := pf(9+i*2), pi(10+i*2); bp > 0 {
			bids = append(bids, QuoteLevel{Price: bp, Vol: bv})
		}
		if ap, av := pf(19+i*2), pi(20+i*2); ap > 0 {
			asks = append(asks, QuoteLevel{Price: ap, Vol: av})
		}
	}
	return LiveQuote{
		Kind:      kind,
		Code:      code,
		Price:     price,
		PreClose:  preClose,
		Open:      open,
		High:      high,
		Low:       low,
		Change:    change,
		ChangePct: changePct,
		Volume:    tencent.VolumeToShares(code, pf(6)), // 科创板为股，其余手 → 股
		Amount:    amount,
		Date:      dateStr,
		Time:      timeStr,
		Trading:   isCNTradingSession(now),
		Halted:    kind != "index" && len(f) > 40 && strings.TrimSpace(f[40]) == quote.TencentHalted && open == 0 && pf(6) == 0,
		Source:    "tencent",
		Bids:      bids,
		Asks:      asks,
	}, nil
}

// errTencentQuotesEmpty：腾讯批量报价 HTTP 200，但请求的代码一个都没解析出来（键格式变化、全部查无此代码等）。
// 作为失败返回，让实时行情源健康统计如实记为失败，而不是“请求成功、推送为空”。
var errTencentQuotesEmpty = errors.New("腾讯批量报价解析出 0 条")

func (p *tdxIntradayPool) fetchTencentQuotes(ctx context.Context, requests []job.StockQuoteRequest, now time.Time) (map[string]LiveQuote, error) {
	parts := make([]string, 0, len(requests))
	lookup := make(map[string]job.StockQuoteRequest, len(requests))
	for _, request := range requests {
		prefix := ds.MarketPrefix(request.Code)
		if prefix == "" {
			continue
		}
		key := prefix + request.Code
		parts = append(parts, key)
		lookup[key] = request
	}
	if len(parts) == 0 {
		return map[string]LiveQuote{}, nil
	}
	u := fmt.Sprintf("https://qt.gtimg.cn/q=%s", strings.Join(parts, ","))
	body, err := ds.GetBodyOnce(ctx, p.http, u, nil)
	if err != nil {
		return nil, err
	}
	result := parseTencentQuotes(string(body), lookup, now)
	if len(result) == 0 {
		// HTTP 层已按 200 记了一次成功，这里改记为失败，数据源健康不再显示 100%。
		ds.RecordSourceEmpty(u)
		return nil, fmt.Errorf("%w（请求 %d 只）", errTencentQuotesEmpty, len(parts))
	}
	return result, nil
}

// parseTencentQuotes 解析腾讯批量报价响应：每行形如 v_sh600519="1~贵州茅台~600519~…";，行间有换行。
// lookup 的键是 sh600519 这样的“市场前缀+代码”；返回 kind:code → 报价。查无此代码的 v_pv_none_match 等行忽略。
func parseTencentQuotes(body string, lookup map[string]job.StockQuoteRequest, now time.Time) map[string]LiveQuote {
	result := make(map[string]LiveQuote, len(lookup))
	for line := range strings.SplitSeq(body, ";") {
		start := strings.IndexByte(line, '"')
		end := strings.LastIndexByte(line, '"')
		if start < 0 || end <= start {
			continue
		}
		request, ok := lookup[tencentQuoteKey(line[:start])]
		if !ok {
			continue
		}
		if quote, parseErr := parseTencentQuote(request.Kind, request.Code, line[start:end+1], now); parseErr == nil {
			result[request.Kind+":"+request.Code] = quote
		}
	}
	return result
}

// tencentQuoteKey 把行首的 `v_sh600519=`、` sh600519 = ` 这类键规范化为 sh600519。
func tencentQuoteKey(raw string) string {
	key, _, _ := strings.Cut(raw, "=")
	key = strings.TrimPrefix(strings.TrimSpace(key), "v_")
	return strings.ToLower(strings.TrimSpace(key))
}

func (s *Server) loadSecurityQuotes(ctx context.Context, requests []job.StockQuoteRequest) (map[string]any, error) {
	result := make(map[string]any, len(requests))
	var emptyErr error
	for start := 0; start < len(requests); start += 50 {
		if start > 0 {
			timer := time.NewTimer(3 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return result, ctx.Err()
			case <-timer.C:
			}
		}
		end := min(start+50, len(requests))
		quotes, err := s.intraday.fetchTencentQuotes(ctx, requests[start:end], s.now())
		if errors.Is(err, errTencentQuotesEmpty) {
			// 某一片全部查无（如只剩退市代码）不影响其他分片推送；所有分片都为空时才作为失败返回。
			emptyErr = err
			continue
		}
		if err != nil {
			return result, err
		}
		for key, quote := range quotes {
			result[key] = quote
		}
	}
	if len(result) == 0 && emptyErr != nil {
		return result, emptyErr
	}
	return result, nil
}

func (p *tdxIntradayPool) fetchTDXQuote(kind, code string, now time.Time) (LiveQuote, error) {
	started := time.Now()
	c, err := p.borrow()
	if err != nil {
		p.recordHealth(started, err)
		return LiveQuote{}, err
	}
	reply, err := c.GetSecurityQuotes([]uint8{tdxMarket(code)}, []string{code})
	p.release(c, err)
	p.recordHealth(started, err)
	if err != nil {
		return LiveQuote{}, err
	}
	if len(reply.List) == 0 {
		return LiveQuote{}, fmt.Errorf("tdx 无此标的盘口")
	}
	q := reply.List[0]
	// gotdx 报价一律按“分”解码，场内基金协议单位是“厘”：价格与五档都要再换算（否则 ETF 放大 10 倍）
	fix := func(p float64) float64 { return quote.TDXQuotePrice(tdxMarket(code), code, kind == "index", p) }
	q.Price, q.Close, q.PreClose, q.Open, q.High, q.Low = fix(q.Price), fix(q.Close), fix(q.PreClose), fix(q.Open), fix(q.High), fix(q.Low)
	price := q.Price
	if price <= 0 {
		price = q.Close
	}
	if price <= 0 {
		price = q.PreClose
	}
	var change, changePct float64
	if q.PreClose > 0 && price > 0 {
		change = price - q.PreClose
		changePct = change / q.PreClose
	}
	var bids, asks []QuoteLevel
	for _, lv := range q.BidLevels {
		if lv.Price > 0 {
			bids = append(bids, QuoteLevel{Price: fix(lv.Price), Vol: int64(lv.Vol)})
		}
	}
	for _, lv := range q.AskLevels {
		if lv.Price > 0 {
			asks = append(asks, QuoteLevel{Price: fix(lv.Price), Vol: int64(lv.Vol)})
		}
	}
	sh := now.In(ds.Shanghai)
	timeStr := sh.Format("2006-01-02 15:04:05")
	if q.ServerTime != "" {
		timeStr = sh.Format("2006-01-02") + " " + q.ServerTime
	}
	return LiveQuote{
		Kind:      kind,
		Code:      code,
		Price:     price,
		PreClose:  q.PreClose,
		Open:      q.Open,
		High:      q.High,
		Low:       q.Low,
		Change:    change,
		ChangePct: changePct,
		Volume:    float64(q.Vol) * 100,
		Amount:    q.Amount,
		Date:      sh.Format("2006-01-02"),
		Time:      timeStr,
		Trading:   isCNTradingSession(now),
		Source:    "tdx",
		Bids:      bids,
		Asks:      asks,
	}, nil
}
