package binance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
)

var _ ds.PerpSource = (*Source)(nil)
var _ ds.LongShortRatioSource = (*Source)(nil)

// X2 U 本位永续公共行情（无需 API Key）：/fapi/v1/klines、/fapi/v1/fundingRate、/futures/data/openInterestHist；
// X4 多空账户比 /futures/data/globalLongShortAccountRatio。
// fapi 无公共镜像：451/403 短路该地址 30 分钟并记入源健康（请求层统一记录），短路期内直接报错不重试；
// 请求用 GetBodyOnce 单次不重试（429 立即失败，对限频主机重试只会延长封禁）。
// 永续与现货的短路互相独立（不同主机）；现货候选镜像降级逻辑不受影响。

const perpDefaultBase = "https://fapi.binance.com"

func (s *Source) perpBaseURL() string {
	if s.perpBase != "" {
		return s.perpBase
	}
	return perpDefaultBase
}

func (s *Source) perpGet(ctx context.Context, path string, v any) error {
	base := s.perpBaseURL()
	if s.perpGate.Blocked(base, s.now()) {
		return fmt.Errorf("binance: fapi 因 451/403 短路，%s 后重试", ds.VenueBlockCooldown)
	}
	s.mu.Lock()
	wait := time.Until(s.perpNext)
	s.perpNext = time.Now().Add(max(wait, 0) + 200*time.Millisecond)
	s.mu.Unlock()
	if wait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	body, err := ds.GetBodyOnce(ctx, s.http, base+path, nil)
	if err != nil {
		var he *ds.HTTPError
		if errors.As(err, &he) && (he.Status == http.StatusUnavailableForLegalReasons || he.Status == http.StatusForbidden) {
			s.perpGate.Block(base, s.now())
		}
		return fmt.Errorf("binance: %w", notListed(err))
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("binance: decode %.200s: %w", body, err)
	}
	return nil
}

// PerpKlines 返回 [from,to) 内已收盘的 U 本位永续 K 线，升序；单次最多 ds.PerpMaxPages 页。
func (s *Source) PerpKlines(ctx context.Context, symbol, interval string, from, to int64) ([]ds.Kline, error) {
	d, ok := ds.KlineIntervals[interval]
	if !ok {
		return nil, fmt.Errorf("binance: unsupported interval %q", interval)
	}
	var out []ds.Kline
	for page, start := 0, from; start < to && page < ds.PerpMaxPages; page++ {
		var rows [][]json.RawMessage
		q := fmt.Sprintf("/fapi/v1/klines?symbol=%s&interval=%s&startTime=%d&endTime=%d&limit=1000", symbol, interval, start, to-1)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		pageKs, err := parse(rows)
		if err != nil {
			return nil, fmt.Errorf("binance %s: %w", symbol, err)
		}
		for _, k := range pageKs {
			if k.T >= from && k.T < to {
				out = append(out, k)
			}
		}
		if len(pageKs) < 1000 {
			break
		}
		start = pageKs[len(pageKs)-1].T + d.Milliseconds()
	}
	return ds.ClosedKlines(out, interval, s.now()), nil
}

// FundingHistory 返回 [from,to) 内的资金费率结算记录，升序（币安按 startTime 向前翻页）。
// fundingTime 带毫秒抖动（如 1795766400001），归整到整秒与 OKX 整点结算对齐（RN4）。
func (s *Source) FundingHistory(ctx context.Context, symbol string, from, to int64) ([]ds.FundingRate, error) {
	var out []ds.FundingRate
	for page, start := 0, from; start < to && page < ds.PerpMaxPages; page++ {
		var rows []struct {
			FundingTime int64  `json:"fundingTime"`
			FundingRate string `json:"fundingRate"`
		}
		q := fmt.Sprintf("/fapi/v1/fundingRate?symbol=%s&startTime=%d&endTime=%d&limit=1000", symbol, start, to-1)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			rate, err := strconv.ParseFloat(r.FundingRate, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: funding rate %q: %w", r.FundingRate, err)
			}
			if r.FundingTime >= from && r.FundingTime < to {
				out = append(out, ds.FundingRate{T: r.FundingTime - r.FundingTime%1000, Rate: rate})
			}
		}
		if len(rows) < 1000 {
			break
		}
		start = rows[len(rows)-1].FundingTime + 1
	}
	return out, nil
}

// OpenInterestHistory 返回 [from,to) 内的持仓量快照，升序；period 用统一写法（1H → 币安 1h）。
// v8-G5：与主动买卖比同一套取数窗口（flowWindows）——起点夹到 30 天以内（更早报 -1130 / http 400，
// 默认 oiDays=30 首轮正踩边界，持仓量永远同步不上），每页不超过 500 个桶（接口回区间内最新的 limit 条，向后翻页会漏区间前段）。
func (s *Source) OpenInterestHistory(ctx context.Context, symbol, period string, from, to int64) ([]ds.OpenInterest, error) {
	p, _, wins, err := s.flowWindows(period, from, to)
	if err != nil {
		return nil, fmt.Errorf("binance: unsupported oi period %q", period)
	}
	var out []ds.OpenInterest
	for _, w := range wins {
		var rows []struct {
			Timestamp            int64  `json:"timestamp"`
			SumOpenInterest      string `json:"sumOpenInterest"`
			SumOpenInterestValue string `json:"sumOpenInterestValue"`
		}
		q := fmt.Sprintf("/futures/data/openInterestHist?symbol=%s&period=%s&startTime=%d&endTime=%d&limit=%d", symbol, p, w[0], w[1]-1, flowPageLimit)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			oi, err := strconv.ParseFloat(r.SumOpenInterest, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: oi %q: %w", r.SumOpenInterest, err)
			}
			oiUSD, err := strconv.ParseFloat(r.SumOpenInterestValue, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: oi usd %q: %w", r.SumOpenInterestValue, err)
			}
			if r.Timestamp >= w[0] && r.Timestamp < w[1] {
				out = append(out, ds.OpenInterest{T: r.Timestamp, OI: &oi, OIUSD: oiUSD})
			}
		}
	}
	return out, nil
}

// LongShortRatio 返回 [from,to) 内的多空账户比快照，升序；period 统一写法（1H → 币安 1h）。取数窗口同 OpenInterestHistory（v8-G5）。
// 币安提供 longAccount/shortAccount 占比（0–1）与 longShortRatio 比值；沿用 fapi 451/403 短路与 429 单次不重试。
// 响应键 longAccount/shortAccount/longShortRatio/timestamp 均为多字符且无仅大小写不同的冲突键，仍全部显式声明。
func (s *Source) LongShortRatio(ctx context.Context, symbol, period string, from, to int64) ([]ds.LongShort, error) {
	p, _, wins, err := s.flowWindows(period, from, to)
	if err != nil {
		return nil, fmt.Errorf("binance: unsupported lsr period %q", period)
	}
	var out []ds.LongShort
	for _, w := range wins {
		var rows []struct {
			Timestamp      int64  `json:"timestamp"`
			LongAccount    string `json:"longAccount"`
			ShortAccount   string `json:"shortAccount"`
			LongShortRatio string `json:"longShortRatio"`
		}
		q := fmt.Sprintf("/futures/data/globalLongShortAccountRatio?symbol=%s&period=%s&startTime=%d&endTime=%d&limit=%d", symbol, p, w[0], w[1]-1, flowPageLimit)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			ratio, err := strconv.ParseFloat(r.LongShortRatio, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: lsr ratio %q: %w", r.LongShortRatio, err)
			}
			longPct, err := strconv.ParseFloat(r.LongAccount, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: lsr long %q: %w", r.LongAccount, err)
			}
			shortPct, err := strconv.ParseFloat(r.ShortAccount, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: lsr short %q: %w", r.ShortAccount, err)
			}
			if r.Timestamp >= w[0] && r.Timestamp < w[1] {
				out = append(out, ds.LongShort{T: r.Timestamp, Ratio: ratio, LongPct: &longPct, ShortPct: &shortPct})
			}
		}
	}
	return out, nil
}
