package datasource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// UserAgent 是数据请求统一使用的 UA。
const UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"

// GetBody 发起 GET 请求并返回响应体；网络错误和 5xx 会重试（共 3 次，退避 2s/5s）。
// 429 / 403 / 501 视为限流或封禁（见 IsBlocked），不重试：几秒内重试只会延长封禁。
func GetBody(ctx context.Context, c *http.Client, url string, header map[string]string) ([]byte, error) {
	return getWithBackoff(ctx, c, url, header, []time.Duration{0, 2 * time.Second, 5 * time.Second})
}

// GetBodyOnce 只请求一次、不重试。用于会封 IP 的接口：对被封的主机重试只会延长封禁。
func GetBodyOnce(ctx context.Context, c *http.Client, url string, header map[string]string) ([]byte, error) {
	return getWithBackoff(ctx, c, url, header, []time.Duration{0})
}

func getWithBackoff(ctx context.Context, c *http.Client, url string, header map[string]string, backoff []time.Duration) ([]byte, error) {
	var lastErr error
	for _, d := range backoff {
		if d > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(d):
			}
		}
		body, retry, err := getOnce(ctx, c, url, header)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return nil, lastErr
}

func getOnce(ctx context.Context, c *http.Client, url string, header map[string]string) ([]byte, bool, error) {
	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", UserAgent)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		RecordSourceHealth(url, 0, time.Since(started), true)
		return nil, ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, true, err
	}
	if resp.StatusCode != http.StatusOK {
		RecordSourceHealth(url, resp.StatusCode, time.Since(started), true)
		// 429 与 IsBlocked 口径一致按限流处理，交给调用方的冷却 / 熔断，不在这里重试。
		retry := resp.StatusCode >= 500 && resp.StatusCode != http.StatusNotImplemented
		return nil, retry, &HTTPError{Status: resp.StatusCode, Body: errorBodyPrefix(body)}
	}
	RecordSourceHealth(url, resp.StatusCode, time.Since(started), false)
	return body, false, nil
}

// HTTPError 是非 200 响应。501（腾讯 WAF 拦截页）不重试。
type HTTPError struct {
	Status     int
	RetryAfter string // 原始 Retry-After（秒数或 HTTP 日期），只用于调度。
	// Body 是响应正文的前 512 字节（只用于识别交易所业务错误码，如币安 -1121；不进日志、不回给前端）。
	Body string
}

// errorBodyPrefix 截取错误响应正文的前 512 字节。
func errorBodyPrefix(b []byte) string {
	if len(b) > 512 {
		b = b[:512]
	}
	return string(b)
}

func (e *HTTPError) Error() string { return fmt.Sprintf("http %d", e.Status) }

// IsBlocked 判断错误是否像被服务端封禁 / 限流（403、429、501），调用方应停止请求一段时间。
func IsBlocked(err error) bool {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.Status == 403 || he.Status == 429 || he.Status == 501
	}
	return false
}

// Shanghai 是 A股本地时区。
var Shanghai = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

// InCNTradingSession 判断 A 股交易时段（工作日，含集合竞价与收盘缓冲：
// 09:15–11:32、12:58–15:05，Asia/Shanghai）。与 web 盘中行情口径一致，
// 供 TDX 监控缓存时长与异动新闻采集判断是否处于交易时段。
func InCNTradingSession(now time.Time) bool {
	t := now.In(Shanghai)
	wd := t.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return false
	}
	hm := t.Hour()*100 + t.Minute()
	return (hm >= 915 && hm <= 1132) || (hm >= 1258 && hm <= 1505)
}

// LatestFinalDate 返回 A股当前"已定稿"的最后一个日期：15:30 之前只到昨天。
// 插件用它过滤盘中未完成的数据。
func LatestFinalDate(now time.Time) string {
	t := now.In(Shanghai)
	if t.Hour() < 15 || (t.Hour() == 15 && t.Minute() < 30) {
		t = t.AddDate(0, 0, -1)
	}
	return t.Format("2006-01-02")
}

// ClipFinal 去掉晚于 LatestFinalDate 的点。
func ClipFinal(pts []Point, now time.Time) []Point {
	last := LatestFinalDate(now)
	out := pts[:0]
	for _, p := range pts {
		if p.Date <= last {
			out = append(out, p)
		}
	}
	return out
}

// ClipFinalBars 去掉晚于 LatestFinalDate 的个股日线，和指标点使用同一截止口径。
func ClipFinalBars(bars []StockBar, now time.Time) []StockBar {
	last := LatestFinalDate(now)
	out := bars[:0]
	for _, bar := range bars {
		if bar.Date <= last {
			out = append(out, bar)
		}
	}
	return out
}

// PartialFetchError 表示长历史分段拉取中途失败：Points 是失败前已拿到的连续部分（从请求起点开始）。
// 调用方可以先把这部分落库，下次从断点续拉，而不是每次都从头请求（被限流的源会越拉越封）。
type PartialFetchError struct {
	Source string
	Points []Point
	Err    error
}

func (e *PartialFetchError) Error() string { return e.Err.Error() }
func (e *PartialFetchError) Unwrap() error { return e.Err }
