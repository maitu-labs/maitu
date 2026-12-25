// Package csindex 是中证指数官网数据插件：沪深300 PE(TTM)、收盘价，中证全指成交额。
// perf 接口实测不受东财那样的限流影响，可作为指数收盘价的备用源。
package csindex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
)

const Name = "csindex"

func init() {
	plugin.MustRegister(plugin.Manifest{Name: Name, Kind: plugin.KindMetric, Label: "中证指数官网",
		Description: "指数收盘价、市盈率、成交额（perf/index-perf），不受限流影响"})
	ds.Register(Name, func(env ds.Env) (ds.Source, error) {
		now := env.Now
		if now == nil {
			// 测试与部分命令用空的 ds.Env 建 Hub：请求失败走到出错分支时 s.now() 不能是 nil。
			now = time.Now
		}
		return &Source{http: env.HTTP, now: now}, nil
	})
}

type Source struct {
	http *http.Client
	now  func() time.Time
}

func (s *Source) Name() string { return Name }
func (s *Source) Provides() []ds.MetricID {
	return []ds.MetricID{ds.CNHS300PE, ds.CNHS300Close, ds.CNHS300TRClose, ds.CNCSIAllAmount}
}

const perfURL = "https://www.csindex.com.cn/csindex-home/perf/index-perf?indexCode=%s&startDate=%s&endDate=%s"

// FetchPerf 拉取中证官网任意指数在 [from, to] 的每日收盘价、市盈率与成交额。
// 中证官网 index-perf 接口的 endDate 对 000300 / 000985 等指数存在当日边界截断（半开区间），
// 查询时向后多传 1 天，再由调用方按 [from, to] 与 LatestFinalDate 截断。
func FetchPerf(ctx context.Context, client *http.Client, code string, from, to time.Time) ([]Row, error) {
	u := fmt.Sprintf(perfURL, code, from.Format("20060102"), to.AddDate(0, 0, 1).Format("20060102"))
	// 只请求一次：重试与退避由 PerfCache 统一负责，保证每次重试都经过 PaceCSIndex 限速。
	body, err := ds.GetBodyOnce(ctx, client, u, nil)
	if err != nil {
		return nil, fmt.Errorf("csindex perf %s: %w", code, err)
	}
	rows, err := ParsePerf(body)
	if err != nil {
		return nil, err
	}
	toDate := to.Format("2006-01-02")
	filtered := rows[:0]
	for _, r := range rows {
		if r.Date <= toDate {
			filtered = append(filtered, r)
		}
	}
	return filtered, nil
}

func MetricField(m ds.MetricID) (code string, pick func(Row) *float64) {
	switch m {
	case ds.CNHS300PE:
		code, pick = "000300", func(r Row) *float64 { return r.PE }
	case ds.CNHS300Close:
		code, pick = "000300", func(r Row) *float64 { return r.Close }
	case ds.CNHS300TRClose:
		code, pick = "H00300", func(r Row) *float64 { return r.Close }
	case ds.CNCSIAllAmount:
		code, pick = "000985", func(r Row) *float64 {
			if r.TradingValue == nil {
				return nil
			}
			v := *r.TradingValue * 1e8 // 接口单位为亿元
			return &v
		}
	default:
		return "", nil
	}
	return code, pick
}

func (s *Source) Fetch(ctx context.Context, m ds.MetricID, from, to time.Time) ([]ds.Point, error) {
	code, pick := MetricField(m)
	if code == "" {
		return nil, fmt.Errorf("csindex: unsupported metric %s", m)
	}
	if m == ds.CNHS300TRClose {
		if s.http == nil {
			return nil, fmt.Errorf("csindex: missing HTTP client")
		}
		rows, err := SharedPerfCache().FetchOnce(ctx, code, from, to, func(ctx context.Context) ([]Row, error) {
			// 整段按缓存的请求时限取消，不能让通用客户端 60 秒的超时截断长历史。
			client := *s.http
			client.Timeout = 0
			return FetchPerf(ctx, &client, code, from, to)
		})
		if err != nil {
			return nil, err
		}
		return ds.ClipFinal(Points(rows, pick), s.now()), nil
	}
	rows, err := FetchPerfSegments(ctx, SharedPerfCache(), code, from, to, func(ctx context.Context, from, to time.Time) ([]Row, error) {
		return FetchPerf(ctx, s.http, code, from, to)
	})
	if err != nil {
		// 前面几段已经拿到：带回给调用方先落库，下次从断点续拉。
		if pts := ds.ClipFinal(Points(rows, pick), s.now()); len(pts) > 0 {
			return nil, &ds.PartialFetchError{Source: Name, Points: pts, Err: err}
		}
		return nil, err
	}
	return ds.ClipFinal(Points(rows, pick), s.now()), nil
}

// perfSegmentYears：长区间按这么多年一段分开请求。实测测试机一次拉 2005 年至今的完整历史（约 1.6–1.9MB）
// 要 47–60 秒，单次请求必然超时；分段后每段几秒，失败只重试这一段，成功的段各自缓存。
const perfSegmentYears = 2

// PerfSegments 把 [from, to] 切成首尾相接、互不重叠的若干段（每段不超过 perfSegmentYears 年）。
// 切分只取决于 from 与 to，收盘价与 PE 共用同一起点时命中同一组缓存。
func PerfSegments(from, to time.Time) [][2]time.Time {
	var out [][2]time.Time
	for start := from; !start.After(to); {
		end := start.AddDate(perfSegmentYears, 0, -1)
		if end.After(to) {
			end = to
		}
		out = append(out, [2]time.Time{start, end})
		start = end.AddDate(0, 0, 1)
	}
	return out
}

// FetchPerfSegments 分段拉取 index-perf 并按日期合并。某一段失败时返回错误，同时返回失败前已拿到的各段
// （从 from 起连续），调用方可以先保存这部分；已成功的段也留在缓存里。
func FetchPerfSegments(ctx context.Context, cache *PerfCache, code string, from, to time.Time, fetch func(context.Context, time.Time, time.Time) ([]Row, error)) ([]Row, error) {
	var out []Row
	seen := map[string]bool{}
	for _, seg := range PerfSegments(from, to) {
		rows, err := cache.Fetch(ctx, code, seg[0], seg[1], func(ctx context.Context) ([]Row, error) {
			return fetch(ctx, seg[0], seg[1])
		})
		if err != nil {
			sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
			return out, fmt.Errorf("%s ~ %s：%w", seg[0].Format(time.DateOnly), seg[1].Format(time.DateOnly), err)
		}
		for _, row := range rows {
			if !seen[row.Date] {
				seen[row.Date] = true
				out = append(out, row)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

// Row 是 index-perf 的一行。字段可能为 null。
type Row struct {
	Date         string   // YYYY-MM-DD
	Close        *float64 `json:"close"`
	PE           *float64 `json:"peg"`          // 实测与 PE(TTM) 接近，口径待核实（见设计文档 §2）
	TradingValue *float64 `json:"tradingValue"` // 亿元
}

// ParsePerf 解析 index-perf 响应，丢弃周末行与非交易日“回显行”。
//
// 回显行：startDate 落在非交易日（元旦、国庆这类工作日假期，或周末）时，接口会多回一行日期就是 startDate、
// 其余字段与下一个交易日一模一样的行（实测 startDate=20210101 回 2021-01-01 一行，收盘价等于 2021-01-04）。
// 长历史按两年一段请求、每段从奇数年 1 月 1 日开始，于是 2007、2009……2025 年的元旦都被写进了本地库；
// 这一行还把下一个交易日的收盘价提前放在假期，回测里会偷看一天。真实的相邻两个交易日不会开高低收、
// 成交量、成交额全都一样，所以“与后一行除日期外完全相同”的行一律丢弃（保留后一行）。
//
// 假期行：个别指数在假期也有一行（实测 H00300、000985 在 2018-06-18 端午有收盘价，成交量、成交额都是 0）。
// 成交量和成交额都为 0、并且前后相邻两行都有成交量（夹在两个正常交易日中间）的，也丢弃。
// 连续多行为 0 的不丢：H00300 的成交量从 2009-10-21 才开始有（之前每行都是 0），两年一段的 2009–2010 段
// 跨过这个变化点，前半段的真实交易日不能当假期行丢掉。只有一侧可比（响应的第一行或最后一行）的也不丢，
// 留给数据健康“指数日线非交易日行”去报。
func ParsePerf(body []byte) ([]Row, error) {
	var r struct {
		Code string            `json:"code"`
		Msg  string            `json:"msg"`
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("csindex: decode: %w", err)
	}
	if r.Code != "200" {
		return nil, fmt.Errorf("csindex: code %s: %s", r.Code, r.Msg)
	}
	type parsed struct {
		row     Row
		payload string // 除 tradeDate 外的全部字段（键已排序），用来认出回显行
		idle    bool   // 成交量明确为 0 且没有成交额
		traded  bool   // 成交量大于 0
	}
	out := make([]parsed, 0, len(r.Data))
	for _, raw := range r.Data {
		var x struct {
			TradeDate  string   `json:"tradeDate"`
			TradingVol *float64 `json:"tradingVol"`
			Row
		}
		if err := json.Unmarshal(raw, &x); err != nil {
			return nil, fmt.Errorf("csindex: decode row: %w", err)
		}
		t, err := time.Parse("20060102", x.TradeDate)
		if err != nil {
			return nil, fmt.Errorf("csindex: bad tradeDate %q", x.TradeDate)
		}
		if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, fmt.Errorf("csindex: decode row: %w", err)
		}
		delete(fields, "tradeDate")
		payload, _ := json.Marshal(fields) // map 按键排序编码，同样的内容得到同样的串
		row := x.Row
		row.Date = t.Format("2006-01-02")
		idle := x.TradingVol != nil && *x.TradingVol == 0 && (x.TradingValue == nil || *x.TradingValue == 0)
		traded := x.TradingVol != nil && *x.TradingVol > 0
		out = append(out, parsed{row: row, payload: string(payload), idle: idle, traded: traded})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].row.Date < out[j].row.Date })
	kept := make([]parsed, 0, len(out))
	for i, p := range out {
		if i+1 < len(out) && out[i+1].row.Date != p.row.Date && out[i+1].payload == p.payload {
			continue // 回显行：与下一个交易日除日期外完全相同
		}
		kept = append(kept, p)
	}
	rows := make([]Row, 0, len(kept))
	for i, p := range kept {
		if p.idle && i > 0 && i+1 < len(kept) && kept[i-1].traded && kept[i+1].traded {
			continue // 假期行：前后两个交易日都有成交，夹在中间的这一天没有
		}
		rows = append(rows, p.row)
	}
	return rows, nil
}

// Points 取出某一字段，跳过空值和非正值。
func Points(rows []Row, pick func(Row) *float64) []ds.Point {
	out := make([]ds.Point, 0, len(rows))
	for _, r := range rows {
		if v := pick(r); v != nil && *v > 0 {
			out = append(out, ds.Point{Date: r.Date, Value: *v})
		}
	}
	return out
}
