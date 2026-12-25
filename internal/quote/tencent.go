package quote

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// tencentMaxBatch：腾讯 1–200 只都能足量返回，备源和主源保持一致按 80 只一批（V9a 第 3 节）。
const tencentMaxBatch = 80

// HTTPGet 取一个 URL 的响应体；由装配方注入（走 datasource 的限速与健康统计）。
type HTTPGet func(ctx context.Context, url string) ([]byte, error)

// TencentSource 是腾讯批量报价源（qt.gtimg.cn/q=）。
type TencentSource struct {
	get HTTPGet
	now func() time.Time
	// OnEmpty 在 HTTP 成功但一只都没解析出来时调用（装配方用它把数据源健康里的这次请求改记为失败）。
	OnEmpty func(url string)
}

// NewTencentSource 创建腾讯源；get 为空时用 3 秒超时的直连 HTTP 客户端。
func NewTencentSource(get HTTPGet) *TencentSource {
	if get == nil {
		client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
		get = func(ctx context.Context, url string) ([]byte, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return nil, err
			}
			resp, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("腾讯报价 HTTP %d", resp.StatusCode)
			}
			return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		}
	}
	return &TencentSource{get: get, now: time.Now}
}

func (s *TencentSource) Name() string  { return "tencent" }
func (s *TencentSource) Label() string { return "腾讯批量报价" }
func (s *TencentSource) MaxBatch() int { return tencentMaxBatch }
func (s *TencentSource) Stamped() bool { return true }
func (s *TencentSource) Close()        {}

// Quotes 批量取报价；按行首键（sh600519）对应结果。
func (s *TencentSource) Quotes(ctx context.Context, _ Lane, keys []Key) (map[Key]Quote, error) {
	if len(keys) == 0 {
		return map[Key]Quote{}, nil
	}
	if len(keys) > tencentMaxBatch {
		keys = keys[:tencentMaxBatch]
	}
	parts := make([]string, 0, len(keys))
	lookup := make(map[string][]Key, len(keys))
	for _, k := range keys {
		p := k.Prefixed()
		if _, seen := lookup[p]; !seen {
			parts = append(parts, p)
		}
		lookup[p] = append(lookup[p], k)
	}
	url := "https://qt.gtimg.cn/q=" + strings.Join(parts, ",")
	body, err := s.get(ctx, url)
	if err != nil {
		return nil, err
	}
	out := ParseTencentBatch(string(body), lookup, s.now())
	if len(out) == 0 {
		if s.OnEmpty != nil {
			s.OnEmpty(url)
		}
		return nil, fmt.Errorf("腾讯%w（请求 %d 只）", errEmpty, len(keys))
	}
	return out, nil
}

// ParseTencentBatch 解析腾讯批量报价：每行形如 v_sh600519="1~贵州茅台~600519~…";。
// 行首键规范化为 sh600519（去掉 v_ 与等号，V9a 第 1 节的缺陷）；查无此代码的行忽略。
func ParseTencentBatch(body string, lookup map[string][]Key, now time.Time) map[Key]Quote {
	out := make(map[Key]Quote, len(lookup))
	for line := range strings.SplitSeq(body, ";") {
		start := strings.IndexByte(line, '"')
		end := strings.LastIndexByte(line, '"')
		if start < 0 || end <= start+1 {
			continue
		}
		raw, _, _ := strings.Cut(line[:start], "=")
		id := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "v_")))
		for _, k := range lookup[id] {
			if q, ok := parseTencentFields(k, strings.Split(line[start+1:end], "~"), now); ok {
				out[k] = q
			}
		}
	}
	return out
}

// TencentExchangeTime 校验字段 30。接收时间不能用来判断交易日或除权衔接。
func TencentExchangeTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) != 14 {
		return time.Time{}, fmt.Errorf("腾讯报价快照时间无效")
	}
	return time.ParseInLocation("20060102150405", raw, Shanghai)
}

// parseTencentFields 解析一行腾讯报价字段。成交量：科创板为股，其余为手（统一换算为股）；
// 快照时间取字段 30（交易所快照时间，精确到秒）。
func parseTencentFields(k Key, f []string, now time.Time) (Quote, bool) {
	if len(f) < 38 {
		return Quote{}, false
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
	q := Quote{Kind: k.Kind, Code: k.Code, Price: pf(3), PreClose: pf(4), Open: pf(5), High: pf(33), Low: pf(34), Source: "tencent"}
	vol := pf(6)
	if !k.STAR() {
		vol *= 100
	}
	q.Volume = vol
	q.Amount = pf(37) * 1e4
	if parts := strings.Split(f[35], "/"); len(parts) == 3 {
		if a, err := strconv.ParseFloat(parts[2], 64); err == nil && a > 0 {
			q.Amount = a
		}
	}
	for i := range 5 {
		if bp, bv := pf(9+i*2), pi(10+i*2); bp > 0 {
			q.Bids = append(q.Bids, Level{Price: bp, Vol: bv})
		}
		if ap, av := pf(19+i*2), pi(20+i*2); ap > 0 {
			q.Asks = append(q.Asks, Level{Price: ap, Vol: av})
		}
	}
	if k.Kind == KindIndex {
		q.Bids, q.Asks = nil, nil
	}
	q.Halted = len(f) > 40 && strings.TrimSpace(f[40]) == TencentHalted && q.quiet()
	q.finish()
	if q.Price <= 0 {
		return Quote{}, false
	}
	dt, err := TencentExchangeTime(f[30])
	if err != nil {
		return Quote{}, false
	}
	q.Date, q.Time = dt.Format(time.DateOnly), dt.Format(time.DateTime)
	q.ExchangeTime, q.RecvAt = true, now.UnixMilli()
	return q, true
}
