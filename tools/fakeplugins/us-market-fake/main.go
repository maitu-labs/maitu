// us-market-fake：只用于验收与体验评审的假美股插件（协议 v2 market_source，markets = US）。
//
// 不访问任何网络，价格按代码和时间确定性地生成（几条不同周期的正弦叠加一点按分钟的噪声），
// 美股常规时段内报价随时间变化、分钟 K 一根根长出来；休市时返回最近一次常规时段的收盘价并标 session=closed（与 U1 口径一致）。
// 交易日历、提前收盘、夏令时直接用宿主的 internal/market（NYSE 规则），与真实插件的口径一致。
//
// 构建（发布镜像是 distroless，只能跑静态二进制）：
//
//	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o tools/fakeplugins/us-market-fake/plugin ./tools/fakeplugins/us-market-fake
//
// 安装：把 tools/fakeplugins 目录登记为本地插件源（mt plugin add-source -name 假插件 <目录>），再到“插件”页安装。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/market"
)

type sec struct {
	Symbol, NameCn, NameEn, Type, Exchange string
	Base                                   float64
}

var secs = []sec{
	{"AAPL", "苹果", "Apple Inc.", "stock", "NASDAQ", 232},
	{"NVDA", "英伟达", "NVIDIA Corporation", "stock", "NASDAQ", 141},
	{"TSLA", "特斯拉", "Tesla, Inc.", "stock", "NASDAQ", 428},
	{"MSFT", "微软", "Microsoft Corporation", "stock", "NASDAQ", 446},
	{"AMZN", "亚马逊", "Amazon.com, Inc.", "stock", "NASDAQ", 224},
	{"GOOGL", "谷歌-A", "Alphabet Inc. Class A", "stock", "NASDAQ", 192},
	{"BRK.B", "伯克希尔哈撒韦-B", "Berkshire Hathaway Inc. Class B", "stock", "NYSE", 468},
	{"MULN", "", "Mullen Automotive Inc.", "stock", "NASDAQ", 0.4231},
	{"BABA", "阿里巴巴", "Alibaba Group Holding Limited", "adr", "NYSE", 86},
	{"PDD", "拼多多", "PDD Holdings Inc.", "adr", "NASDAQ", 104},
	{"JD", "京东", "JD.com, Inc.", "adr", "NASDAQ", 36},
	{"BIDU", "百度", "Baidu, Inc.", "adr", "NASDAQ", 86},
	{"NIO", "蔚来", "NIO Inc.", "adr", "NYSE", 4.62},
	{"BILI", "哔哩哔哩", "Bilibili Inc.", "adr", "NASDAQ", 18.7},
	{"QQQ", "纳指100ETF", "Invesco QQQ Trust", "etf", "NASDAQ", 528},
	{"SPY", "标普500ETF", "SPDR S&P 500 ETF Trust", "etf", "NYSE Arca", 604},
	{"SOXX", "半导体ETF", "iShares Semiconductor ETF", "etf", "NASDAQ", 221},
	{"KWEB", "中概互联网ETF", "KraneShares CSI China Internet ETF", "etf", "NYSE Arca", 30.4},
	{"SPX", "标普500", "S&P 500 Index", "index", "INDEX", 6050},
	{"NDX", "纳斯达克100", "NASDAQ-100 Index", "index", "INDEX", 21600},
	{"DJI", "道琼斯", "Dow Jones Industrial Average", "index", "INDEX", 43800},
	{"IXIC", "纳斯达克综合", "NASDAQ Composite Index", "index", "INDEX", 19900},
	{"SOX", "费城半导体", "PHLX Semiconductor Index", "index", "INDEX", 5020},
}

func find(sym string) (sec, bool) {
	for _, s := range secs {
		if s.Symbol == sym {
			return s, true
		}
	}
	return sec{}, false
}

var us = &market.USMeta

func hash(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

// price 是 sym 在 t 时刻的假价格：确定性、连续，日内有小波动。
func price(s sec, t time.Time) float64 {
	h := hash(s.Symbol)
	ph := func(k uint) float64 { return float64((h>>(k*8))&0xff) / 255 * 2 * math.Pi }
	x := float64(t.Unix())
	tick := t.Unix() / 10
	noise := (float64(hash(s.Symbol, fmt.Sprint(tick))%2001) - 1000) / 1000 * 0.0007
	lr := 0.12*math.Sin(x/(86400*41)+ph(0)) + 0.04*math.Sin(x/(86400*6.7)+ph(1)) + 0.008*math.Sin(x/5400+ph(2)) + 0.003*math.Sin(x/700+ph(3)) + noise
	p := s.Base * math.Exp(lr)
	if p >= 1 {
		return math.Round(p*100) / 100
	}
	return math.Round(p*10000) / 10000
}

func volumeAt(s sec, t time.Time) float64 {
	if s.Type == "index" {
		return 0
	}
	perMinute := 1.2e10 / math.Max(s.Base, 1) / 390
	return math.Round(perMinute / 6 * (1 + 0.6*math.Abs(math.Sin(float64(t.Unix())/1300))))
}

func dayOf(date string) market.Day {
	d, err := market.NYSEDay(date)
	if err != nil {
		return market.Day{Date: date}
	}
	return d
}

// session 返回美东日期 date 的常规时段 [open, close)；休市返回 false。
func session(date string) (time.Time, time.Time, bool) {
	ivs := us.SessionsOn(dayOf(date))
	if len(ivs) == 0 {
		return time.Time{}, time.Time{}, false
	}
	return ivs[0].Open, ivs[len(ivs)-1].Close, true
}

// lastClosed 返回不晚于 now 的最近一次已收盘的常规时段。
func lastClosed(now time.Time, skip int) (open, close time.Time, date string) {
	d := now.In(us.Location())
	for range 30 {
		key := d.Format(time.DateOnly)
		if o, c, ok := session(key); ok && !c.After(now) {
			if skip == 0 {
				return o, c, key
			}
			skip--
		}
		d = d.AddDate(0, 0, -1)
	}
	return time.Time{}, time.Time{}, ""
}

type ohlc struct{ o, h, l, c, v float64 }

// span 采样 [from, to)（每 10 秒一个点，成交量按 10 秒累加），得到开高低收量。
func span(s sec, from, to time.Time) ohlc {
	out := ohlc{o: price(s, from), h: 0, l: math.MaxFloat64}
	for t := from; t.Before(to); t = t.Add(10 * time.Second) {
		p := price(s, t)
		out.h, out.l, out.c = math.Max(out.h, p), math.Min(out.l, p), p
		out.v += volumeAt(s, t)
	}
	if out.c == 0 {
		out.c, out.h, out.l = out.o, out.o, out.o
	}
	return out
}

type quote struct {
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	PrevClose float64 `json:"prevClose"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Volume    float64 `json:"volume"`
	TS        int64   `json:"ts"`
	Delayed   bool    `json:"delayed"`
	DelaySec  int     `json:"delaySec,omitempty"`
	Session   string  `json:"session"`
	Source    string  `json:"source"`
}

func quoteOf(s sec, now time.Time, delayed map[string]bool) quote {
	today := us.LocalDate(now)
	q := quote{Symbol: s.Symbol, Source: "fake"}
	if o, c, ok := session(today); ok && !now.Before(o) && now.Before(c) {
		_, prevClose, _ := lastClosed(now, 0)
		x := span(s, o, now.Add(time.Second))
		q.Price, q.Open, q.High, q.Low, q.Volume = price(s, now), x.o, x.h, x.l, x.v
		q.PrevClose = price(s, prevClose.Add(-time.Minute))
		q.TS, q.Session = now.UnixMilli(), "regular"
	} else {
		o, c, _ := lastClosed(now, 0)
		_, pc, _ := lastClosed(o.Add(-time.Minute), 0)
		x := span(s, o, c)
		q.Price, q.Open, q.High, q.Low, q.Volume = x.c, x.o, x.h, x.l, x.v
		q.PrevClose = price(s, pc.Add(-time.Minute))
		q.TS, q.Session = c.Add(-time.Second).UnixMilli(), "closed"
	}
	if delayed[s.Symbol] && q.Session == "regular" {
		q.Delayed, q.DelaySec = true, 900
	}
	return q
}

type rpcReq struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 8<<20)
	out := json.NewEncoder(os.Stdout)
	delayed := map[string]bool{}
	for in.Scan() {
		var req rpcReq
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			continue
		}
		res, rerr := handle(req, delayed)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rerr != nil {
			resp["error"] = rerr
		} else {
			resp["result"] = res
		}
		_ = out.Encode(resp)
		if req.Method == "shutdown" {
			return
		}
	}
}

func handle(req rpcReq, delayed map[string]bool) (any, *rpcErr) {
	var p map[string]any
	_ = json.Unmarshal(req.Params, &p)
	str := func(k string) string { v, _ := p[k].(string); return v }
	num := func(k string) int64 { v, _ := p[k].(float64); return int64(v) }
	now := time.Now()
	switch req.Method {
	case "initialize":
		if cfg, ok := p["config"].(map[string]any); ok {
			clear(delayed)
			if v, _ := cfg["delayed"].(string); v != "" {
				for _, s := range strings.Split(v, ",") {
					delayed[strings.ToUpper(strings.TrimSpace(s))] = true
				}
			}
		}
		return map[string]any{"protocolVersion": 2, "markets": []string{"US"},
			"capabilities": []string{"meta", "calendar", "securities", "search", "quotes", "bars.daily", "bars.intraday", "actions"}}, nil
	case "health.check":
		return map[string]any{"status": "ok", "message": "假数据插件，只用于验收，不访问网络", "upstreams": []any{}}, nil
	case "shutdown":
		return map[string]any{}, nil
	case "market.meta":
		m := us.Protocol()
		m.ColorConvention, m.DataLicense = "green_up", "假数据（仅用于验收）"
		return m, nil
	case "market.calendar":
		days, err := market.NYSECalendar(str("from"), str("to"))
		if err != nil {
			return nil, &rpcErr{-32602, err.Error()}
		}
		return map[string]any{"days": days}, nil
	case "securities.list":
		items := make([]map[string]any, 0, len(secs))
		for _, s := range secs {
			items = append(items, secJSON(s))
		}
		return map[string]any{"items": items}, nil
	case "securities.search":
		q := strings.ToLower(strings.TrimSpace(str("query") + str("q")))
		var items []map[string]any
		for _, s := range secs {
			if strings.HasPrefix(strings.ToLower(s.Symbol), q) || strings.Contains(s.NameCn, q) || strings.Contains(strings.ToLower(s.NameEn), q) {
				items = append(items, secJSON(s))
			}
		}
		return map[string]any{"items": items}, nil
	case "quotes.snapshot":
		var items []quote
		raw, _ := p["symbols"].([]any)
		for _, r := range raw {
			if s, ok := find(fmt.Sprint(r)); ok {
				items = append(items, quoteOf(s, now, delayed))
			}
		}
		hint := 300
		if o, c, ok := session(us.LocalDate(now)); ok && !now.Before(o) && now.Before(c) {
			hint = 15
		}
		return map[string]any{"asOf": now.UnixMilli(), "pollHintSec": hint, "items": items}, nil
	case "bars.daily":
		s, ok := find(str("symbol"))
		if !ok {
			return map[string]any{"bars": []any{}}, nil
		}
		from, _ := time.Parse(time.DateOnly, str("from"))
		to, _ := time.Parse(time.DateOnly, str("to"))
		var bars []map[string]any
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			o, c, ok := session(d.Format(time.DateOnly))
			if !ok || c.After(now) {
				continue
			}
			x := span(s, o, c)
			bars = append(bars, map[string]any{"date": d.Format(time.DateOnly), "o": x.o, "h": x.h, "l": x.l, "c": x.c, "v": x.v})
		}
		return map[string]any{"bars": bars}, nil
	case "bars.intraday":
		s, ok := find(str("symbol"))
		if !ok {
			return map[string]any{"bars": []any{}}, nil
		}
		step := map[string]time.Duration{"1m": time.Minute, "5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute, "60m": time.Hour}[str("period")]
		from, to := time.UnixMilli(num("from")), time.UnixMilli(num("to"))
		var bars []map[string]any
		for d := from.In(us.Location()); !d.After(to.In(us.Location()).Add(24 * time.Hour)); d = d.AddDate(0, 0, 1) {
			o, c, ok := session(d.Format(time.DateOnly))
			if !ok {
				continue
			}
			for t := o; t.Before(c) && !t.After(now) && !t.After(to); t = t.Add(step) {
				if t.Before(from) {
					continue
				}
				end := slices.MinFunc([]time.Time{t.Add(step), c, now.Add(time.Second)}, func(a, b time.Time) int { return a.Compare(b) })
				x := span(s, t, end)
				bars = append(bars, map[string]any{"t": t.UnixMilli(), "o": x.o, "h": x.h, "l": x.l, "c": x.c, "v": x.v})
			}
		}
		return map[string]any{"bars": bars}, nil
	case "corporate.actions":
		return map[string]any{"items": []any{}}, nil
	}
	return nil, &rpcErr{-32601, "不支持的方法：" + req.Method}
}

func secJSON(s sec) map[string]any {
	return map[string]any{"symbol": s.Symbol, "exchange": s.Exchange, "nameCn": s.NameCn, "nameEn": s.NameEn, "type": s.Type, "currency": "USD", "lot": 1}
}
