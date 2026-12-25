// Package tencent 是腾讯行情的个股 / 场内基金日线插件（web.ifzq.gtimg.cn fqkline），作为备用源。
//
// 实测（2026-11）：
//   - 连续 200 次请求未被限流，单次约 0.4 秒；单次最多返回区间内最新 640 根，需向前分页；
//   - 腾讯的“后复权”序列在非除权日也与不复权涨跌不一致（误差可达 2%），不能用来推算除权乘数；
//   - 不复权日线在股票除权日带分红送转标注（如 {"cqr":"2025-07-16","FHcontent":"10派4.1元"}），
//     据此按交易所公式计算除权参考价与乘数；ETF 分红没有标注，乘数按 1 处理（误差约为年分红率）；
//   - 不提供证券清单（ListStocks 返回 ErrNotSupported），由本地清单或其他数据源提供；
//   - 短时间大量请求会被腾讯 WAF 拦截（返回 501 跳转 waf.tencent.com）：插件限速（默认每 400ms 一次），
//     一旦被拦截即熔断 30 分钟，期间直接返回错误，交给下一个数据源。
package tencent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
)

const Name = "tencent"

func init() {
	plugin.MustRegister(plugin.Manifest{Name: Name, Kind: plugin.KindStock, Label: "腾讯行情",
		Description:  "不复权日线 + 分红送转标注；不提供清单；大量请求会被 WAF 拦截（501）",
		Capabilities: []string{"bars", "ext"},
		Config:       []plugin.Field{{Key: "interval_ms", Label: "请求间隔（毫秒）", Type: "number", Help: "被拦截后自动暂停 30 分钟"}}})
	ds.RegisterStock(Name, func(env ds.Env) (ds.StockSource, error) {
		interval := 400 * time.Millisecond
		if v, ok := ds.OptInt(env.Options["interval_ms"]); ok && v >= 0 {
			interval = time.Duration(v) * time.Millisecond
		}
		return &Source{http: env.HTTP, now: env.Now, interval: interval}, nil
	})
}

type Source struct {
	http     *http.Client
	now      func() time.Time
	interval time.Duration
	// gate 是被拦截后的熔断（暂停 30 分钟），nil 时用进程级共享的 ds.TencentKline：
	// 与指数备用源（ds.FetchIndexDailyTencent）及热重载重建的其他实例共用同一状态。
	gate *ds.Pacer

	mu   sync.Mutex
	next time.Time // 下一次允许发请求的时间（限速）

	extMu sync.Mutex
	ext   map[string][]ds.StockExt // 拉日线时顺带记下的开高低与成交（ds.ExtCollector），由核心取走
}

// TakeExt 实现 ds.ExtCollector：返回并清空拉日线时顺带记下的开高低与成交（不复权，成交量已换算为股；
// fqkline 不带成交额，留空）。备用源也要带上开高低，否则回退写入的日线在 K 线上画不出蜡烛。
func (s *Source) TakeExt() map[string][]ds.StockExt {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	out := s.ext
	s.ext = nil
	return out
}

func (s *Source) breaker() *ds.Pacer {
	if s.gate != nil {
		return s.gate
	}
	return ds.TencentKline
}

// get 限速、熔断后发出请求（不重试：被拦截时重试只会延长封禁）。
func (s *Source) get(ctx context.Context, url string) ([]byte, error) {
	gate := s.breaker()
	if err := gate.Wait(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	now := time.Now()
	wait := s.next.Sub(now)
	s.next = maxTime(now, s.next).Add(s.interval)
	s.mu.Unlock()
	if wait > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	body, err := ds.GetBodyOnce(ctx, s.http, url, nil)
	gate.Observe(err)
	return body, err
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (s *Source) Name() string { return Name }

func (s *Source) ListStocks(context.Context) ([]ds.Stock, error) { return nil, ds.ErrNotSupported }

const (
	klineURL = "https://web.ifzq.gtimg.cn/appstock/app/fqkline/get?param=%s,day,%s,%s,%d,"
	pageSize = 640
)

func (s *Source) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	prefix := ds.MarketPrefix(code)
	if prefix == "" || ds.KindOf(code) == "" {
		return nil, fmt.Errorf("tencent: bad code %q", code)
	}
	if from == "" {
		from = "1990-01-01"
	}
	if to == "" {
		to = s.now().In(ds.Shanghai).Format("2006-01-02")
	}
	var all []rawBar
	for end := to; ; {
		page, err := s.page(ctx, prefix+code, from, end)
		if err != nil {
			return nil, fmt.Errorf("tencent %s: %w", code, err)
		}
		all = append(page, all...)
		if len(page) < pageSize || page[0].date <= from {
			break
		}
		t, _ := time.Parse("2006-01-02", page[0].date)
		end = t.AddDate(0, 0, -1).Format("2006-01-02")
	}
	// 只在第一根有效日线带除权标记时补查，不能用停牌占位行当昨收。
	last := min(to, ds.LatestFinalDate(s.now()))
	for _, first := range all {
		if !first.traded() {
			continue
		}
		if first.date >= from && first.date <= last && first.fh != "" {
			prev, err := s.previousTrade(ctx, prefix+code, first.date)
			if err != nil {
				return nil, fmt.Errorf("tencent %s: %w", code, err)
			}
			all = append([]rawBar{prev}, all...)
		}
		break
	}
	bars, ext := toBarsExt(all, code)
	start, end := 0, len(bars)
	for start < end && bars[start].Date < from {
		start++
	}
	for end > start && bars[end-1].Date > last {
		end--
	}
	bars, ext = bars[start:end], ext[start:end]
	if len(ext) > 0 && !ds.ReturnRequestExt(ctx, ext) {
		s.extMu.Lock()
		if s.ext == nil {
			s.ext = map[string][]ds.StockExt{}
		}
		s.ext[code] = ext
		s.extMu.Unlock()
	}
	return bars, nil
}

func (s *Source) page(ctx context.Context, key, from, to string) ([]rawBar, error) {
	body, err := s.get(ctx, fmt.Sprintf(klineURL, key, from, to, pageSize))
	if err != nil {
		return nil, err
	}
	return parseKline(body, key)
}

func (s *Source) previousTrade(ctx context.Context, key, date string) (rawBar, error) {
	for before := date; ; {
		d, err := time.Parse(time.DateOnly, before)
		if err != nil {
			return rawBar{}, err
		}
		end := d.AddDate(0, 0, -1).Format(time.DateOnly)
		page, err := s.page(ctx, key, "1990-01-01", end)
		if err != nil {
			return rawBar{}, err
		}
		for i := len(page) - 1; i >= 0; i-- {
			if page[i].date <= end && page[i].traded() {
				return page[i], nil
			}
		}
		if len(page) < pageSize || page[0].date >= before {
			return rawBar{}, fmt.Errorf("%s 除权缺少上一交易日收盘价", date)
		}
		before = page[0].date
	}
}

func (r rawBar) traded() bool { return r.close > 0 && r.volume > 0 }

type rawBar struct {
	date   string
	open   float64
	high   float64
	low    float64
	close  float64
	volume float64 // 仅用于停牌过滤；单位科创板为股、其余为手（见 volume.go）
	fh     string  // 分红送转说明，如 "10派4.1元"
}

// parseKline 解析 fqkline 响应。每根 K 线是 [日期, 开, 收, 高, 低, 量, {分红标注}?]，数值为字符串。
func parseKline(body []byte, key string) ([]rawBar, error) {
	var r struct {
		Code int                                   `json:"code"`
		Msg  string                                `json:"msg"`
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("code %d: %s", r.Code, r.Msg)
	}
	var rows [][]json.RawMessage
	if raw, ok := r.Data[key]["day"]; ok {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("decode day: %w", err)
		}
	}
	out := make([]rawBar, 0, len(rows))
	for _, row := range rows {
		if len(row) < 6 {
			return nil, fmt.Errorf("bad bar %s", row)
		}
		var date, opn, cls, hi, lo, vol string
		if json.Unmarshal(row[0], &date) != nil || json.Unmarshal(row[2], &cls) != nil || json.Unmarshal(row[5], &vol) != nil {
			return nil, fmt.Errorf("bad bar %s", row)
		}
		b := rawBar{date: date}
		// 开高低解析失败只影响 K 线蜡烛（记为 0，由读取端按收盘价兜底），不影响收盘价与除权计算。
		if json.Unmarshal(row[1], &opn) == nil && json.Unmarshal(row[3], &hi) == nil && json.Unmarshal(row[4], &lo) == nil {
			b.open, _ = strconv.ParseFloat(opn, 64)
			b.high, _ = strconv.ParseFloat(hi, 64)
			b.low, _ = strconv.ParseFloat(lo, 64)
		}
		var e1, e2 error
		b.close, e1 = strconv.ParseFloat(cls, 64)
		b.volume, e2 = strconv.ParseFloat(vol, 64)
		if e1 != nil || e2 != nil {
			return nil, fmt.Errorf("bad bar %s", row)
		}
		if len(row) > 6 {
			var ann struct {
				FH string `json:"FHcontent"`
			}
			_ = json.Unmarshal(row[6], &ann)
			b.fh = ann.FH
		}
		out = append(out, b)
	}
	return out, nil
}

// toBars 去重、丢弃停牌（无成交）K 线，并按分红送转标注计算除权乘数。
func toBars(raw []rawBar) []ds.StockBar {
	bars, _ := toBarsExt(raw, "")
	return bars
}

// toBarsExt 同 toBars，并返回与日线逐根对齐的扩展字段（开高低、成交量换算为股）。
func toBarsExt(raw []rawBar, code string) ([]ds.StockBar, []ds.StockExt) {
	out := make([]ds.StockBar, 0, len(raw))
	ext := make([]ds.StockExt, 0, len(raw))
	prev := 0.0
	for _, r := range raw {
		if !r.traded() || (len(out) > 0 && r.date <= out[len(out)-1].Date) {
			continue
		}
		mult := 1.0
		if r.fh != "" && prev > 0 {
			mult = ExRightsMult(prev, r.fh)
		}
		out = append(out, ds.StockBar{Date: r.date, Close: r.close, Mult: mult})
		ext = append(ext, ds.StockExt{Date: r.date, Open: r.open, High: r.high, Low: r.low, Volume: VolumeToShares(code, r.volume)})
		prev = r.close
	}
	return out, ext
}

var (
	reBase  = regexp.MustCompile(`^(\d+(?:\.\d+)?)`)
	reGive  = regexp.MustCompile(`送(\d+(?:\.\d+)?)`)
	reTrans = regexp.MustCompile(`转增?(\d+(?:\.\d+)?)`)
	reDiv   = regexp.MustCompile(`派(\d+(?:\.\d+)?)`)
)

// ExRightsMult 按交易所除权公式计算乘数：参考价 = (前收 − 每股派现) ÷ (1 + 每股送转)，乘数 = 前收 ÷ 参考价。
// fh 形如 "10送3转2派1元"（每 10 股）。无法解析时返回 1。配股不处理（近年极少）。
func ExRightsMult(prevClose float64, fh string) float64 {
	m := reBase.FindStringSubmatch(fh)
	if m == nil {
		return 1
	}
	base, _ := strconv.ParseFloat(m[1], 64)
	if base <= 0 {
		return 1
	}
	num := func(re *regexp.Regexp) float64 {
		if x := re.FindStringSubmatch(fh); x != nil {
			v, _ := strconv.ParseFloat(x[1], 64)
			return v / base
		}
		return 0
	}
	ref := (prevClose - num(reDiv)) / (1 + num(reGive) + num(reTrans))
	if ref <= 0 {
		return 1
	}
	return prevClose / ref
}
