package datasource

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/types"
)

// IndexDailyBar 是指数日线，数据源不提供的开高低保留为空值 0。
type IndexDailyBar struct {
	Date   string  `json:"date"`
	Close  float64 `json:"close"`
	Open   float64 `json:"open,omitempty"`
	High   float64 `json:"high,omitempty"`
	Low    float64 `json:"low,omitempty"`
	Amount float64 `json:"amount"` // 元（TDX 提供，腾讯指数日线无成交额时为 0）
}

func (b IndexDailyBar) HasRange() bool { return b.High >= b.Close && b.Low > 0 && b.Low <= b.Close }

// MajorIndexDef 是历史走势页与备用同步支持的主要代表性宽基指数定义。
type MajorIndexDef struct {
	Code   string `json:"code"`
	Market string `json:"market"` // sh | sz
	Name   string `json:"name"`
	Short  string `json:"short"`
	Color  string `json:"color"`
}

// MajorIndices 是常见代表性 A 股宽基指数列表。
var MajorIndices = []MajorIndexDef{
	{Code: "000300", Market: "sh", Name: "沪深300", Short: "沪深300", Color: "#0f172a"},
	{Code: "000001", Market: "sh", Name: "上证指数", Short: "上证指数", Color: "#2563eb"},
	{Code: "399001", Market: "sz", Name: "深证成指", Short: "深证成指", Color: "#7c3aed"},
	{Code: "399006", Market: "sz", Name: "创业板指", Short: "创业板指", Color: "#ea580c"},
	{Code: "000688", Market: "sh", Name: "科创50", Short: "科创50", Color: "#dc2626"},
	{Code: "000905", Market: "sh", Name: "中证500", Short: "中证500", Color: "#0891b2"},
	{Code: "000852", Market: "sh", Name: "中证1000", Short: "中证1000", Color: "#16a34a"},
	{Code: "000922", Market: "sh", Name: "中证红利", Short: "中证红利", Color: "#be185d"},
	{Code: "000985", Market: "sh", Name: "中证全指（全A代表）", Short: "中证全指", Color: "#ca8a04"},
}

func indexMarketPrefix(code string) string {
	for _, m := range MajorIndices {
		if m.Code == code {
			return m.Market
		}
	}
	if strings.HasPrefix(code, "399") {
		return "sz"
	}
	return "sh"
}

var indexFallbackHTTP = &http.Client{
	Timeout:   15 * time.Second,
	Transport: &http.Transport{Proxy: nil},
}

// FetchIndexDailyTDX 通过通达信 TCP GetIndexBars 拉取指数日线（含收盘价与成交额，不受 HTTP 403 限流影响）。
func FetchIndexDailyTDX(ctx context.Context, code string, from, to time.Time, now time.Time) (bars []IndexDailyBar, err error) {
	started := time.Now()
	defer func() { RecordTCPHealth(ctx, TDXHealthHost, started, err) }()
	return fetchIndexDailyTDX(ctx, code, from, to, now)
}

func fetchIndexDailyTDX(ctx context.Context, code string, from, to time.Time, now time.Time) ([]IndexDailyBar, error) {
	hosts := append([]string(nil), gotdx.MainHostAddresses()...)
	if len(hosts) == 0 {
		return nil, fmt.Errorf("tdx: 无可用行情服务器")
	}
	rand.Shuffle(len(hosts), func(i, j int) { hosts[i], hosts[j] = hosts[j], hosts[i] })
	c := gotdx.New(gotdx.WithTCPAddress(hosts[0]), gotdx.WithTCPAddressPool(hosts[1:]...), gotdx.WithTimeoutSec(8))
	if _, err := c.Connect(); err != nil {
		_ = c.Disconnect()
		return nil, fmt.Errorf("tdx index connect: %w", err)
	}
	defer c.Disconnect()

	mkt := types.MarketSH.Uint8()
	if indexMarketPrefix(code) == "sz" {
		mkt = types.MarketSZ.Uint8()
	}
	fromStr := from.Format("2006-01-02")
	toStr := min(to.Format("2006-01-02"), LatestFinalDate(now))
	const pageSize = 400
	var out []IndexDailyBar
	seen := map[string]bool{}
	for start := uint16(0); start < 12000; start += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		reply, err := c.GetIndexBars(types.KLINE_TYPE_DAILY, mkt, code, start, pageSize)
		if err != nil {
			if len(out) > 0 {
				break
			}
			return nil, fmt.Errorf("tdx index %s: %w", code, err)
		}
		if len(reply.List) == 0 {
			break
		}
		earliest := "9999-12-31"
		for _, b := range reply.List {
			d := b.DateTime.Format("2006-01-02")
			if d < earliest {
				earliest = d
			}
			if b.Close <= 0 || d < fromStr || d > toStr || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, IndexDailyBar{Date: d, Close: b.Close, Open: b.Open, High: b.High, Low: b.Low, Amount: b.Amount})
		}
		if len(reply.List) < pageSize || earliest <= fromStr {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

// FetchIndexDailyTencent 通过腾讯 fqkline 接口分页拉取指数历史日线（免费、稳定，不触发中证 403）。
// 与腾讯个股日线源共用 TencentKline 熔断：任一处被 WAF 拦截后两边一起暂停。
func FetchIndexDailyTencent(ctx context.Context, code string, from, to time.Time, now time.Time) ([]IndexDailyBar, error) {
	return fetchTencentIndexBars(ctx, indexFallbackHTTP, TencentKline, indexMarketPrefix(code)+code, from, to, now)
}

// gate 为共享熔断（nil 不熔断）：每页请求前检查、请求后记录，部分成功时吞掉的翻页错误同样会触发熔断。
func fetchTencentIndexBars(ctx context.Context, client *http.Client, gate *Pacer, key string, from, to, now time.Time) ([]IndexDailyBar, error) {
	fromStr := from.Format("2006-01-02")
	toStr := min(to.Format("2006-01-02"), LatestFinalDate(now))
	const pageSize = 640
	var out []IndexDailyBar
	seen := map[string]bool{}
	for end := toStr; end >= fromStr; {
		u := fmt.Sprintf("https://web.ifzq.gtimg.cn/appstock/app/fqkline/get?param=%s,day,%s,%s,%d,", key, fromStr, end, pageSize)
		var body []byte
		err := gate.Wait(ctx)
		if err == nil {
			body, err = GetBodyOnce(ctx, client, u, nil)
			gate.Observe(err)
		}
		if err != nil {
			if len(out) > 0 {
				break
			}
			return nil, fmt.Errorf("tencent index %s: %w", key, err)
		}
		var r struct {
			Code int                                   `json:"code"`
			Data map[string]map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, fmt.Errorf("tencent index %s decode: %w", key, err)
		}
		raw, ok := r.Data[key]["day"]
		if !ok {
			break
		}
		var rows [][]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
			break
		}
		earliest := ""
		for _, row := range rows {
			if len(row) < 3 {
				continue
			}
			var d, cls string
			if json.Unmarshal(row[0], &d) != nil || json.Unmarshal(row[2], &cls) != nil {
				continue
			}
			if earliest == "" || d < earliest {
				earliest = d
			}
			v, err := strconv.ParseFloat(cls, 64)
			if err != nil || v <= 0 || d < fromStr || d > toStr || seen[d] {
				continue
			}
			seen[d] = true
			bar := IndexDailyBar{Date: d, Close: v}
			if len(row) >= 5 {
				bar.Open, bar.High, bar.Low = indexKlinePrice(row[1]), indexKlinePrice(row[3]), indexKlinePrice(row[4])
			}
			out = append(out, bar)
		}
		if len(rows) < pageSize || earliest == "" || earliest <= fromStr {
			break
		}
		t, err := time.Parse("2006-01-02", earliest)
		if err != nil {
			break
		}
		end = t.AddDate(0, 0, -1).Format("2006-01-02")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

func indexKlinePrice(raw json.RawMessage) float64 {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return 0
	}
	value, _ := strconv.ParseFloat(text, 64)
	return value
}

// 备用源入口，单测替换为离线桩以验证回退顺序。
var (
	fetchIndexTDX     = FetchIndexDailyTDX
	fetchIndexTencent = FetchIndexDailyTencent
)

// FetchIndexDailyFallback 依次尝试腾讯行情与通达信 TCP 拉取指数日线（需要成交额时只用通达信），
// 用于中证/东财 403 时的无缝兜底。
func FetchIndexDailyFallback(ctx context.Context, code string, needAmount bool, from, to, now time.Time) (string, []IndexDailyBar, error) {
	var errs []error
	if needAmount {
		bars, err := fetchIndexTDX(ctx, code, from, to, now)
		if err == nil && len(bars) > 0 {
			return "tdx", bars, nil
		}
		if err != nil {
			errs = append(errs, err)
		}
		return "", nil, fmt.Errorf("无可用成交额备用源: %v", errs)
	}
	bars, err := fetchIndexTencent(ctx, code, from, to, now)
	if err == nil && len(bars) > 0 {
		return "tencent", bars, nil
	}
	if err != nil {
		errs = append(errs, err)
	}
	bars, err = fetchIndexTDX(ctx, code, from, to, now)
	if err == nil && len(bars) > 0 {
		return "tdx", bars, nil
	}
	if err != nil {
		errs = append(errs, err)
	}
	return "", nil, fmt.Errorf("指数备用源均失败: %v", errs)
}

// 简单并发安全的 csindex 请求限速与短时缓存，避免多指标/雷达短时并发触发中证 403。
var csindexGate = struct {
	mu   sync.Mutex
	next time.Time
}{}

// PaceCSIndex 控制中证官网两次请求之间至少间隔 450ms，避免触发 WAF 403。
func PaceCSIndex(ctx context.Context) error {
	csindexGate.mu.Lock()
	wait := time.Until(csindexGate.next)
	if wait < 0 {
		wait = 0
	}
	csindexGate.next = time.Now().Add(wait + 450*time.Millisecond)
	csindexGate.mu.Unlock()
	if wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil
}
