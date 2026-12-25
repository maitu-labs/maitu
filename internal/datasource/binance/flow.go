package binance

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

var _ ds.TakerVolumeSource = (*Source)(nil)
var _ ds.TopTraderPositionSource = (*Source)(nil)

// v8-G5：主动买卖比 /futures/data/takerlongshortRatio、大户持仓多空比 /futures/data/topLongShortPositionRatio。
// 实测（2026-12-21）：
//   - 两个接口只认最近 30 天的 startTime，更早报 -1130，所以请求起点夹到 30 天以内（留一个桶的余量）；
//   - 同时给 startTime、endTime 时返回的是区间内“最新”的 limit 条，不是从 startTime 起的 limit 条。
//     这里按每页不超过 limit 个桶切窗口，两种语义下结果一样，不会漏掉区间前段。
// 沿用 fapi 451/403 短路、429 单次不重试与 200ms 页间间隔（perpGet）。

const (
	flowRetention = ds.BinanceStatsDays * 24 * time.Hour
	flowPageLimit = 500
)

// flowWindows 把 [from,to) 切成每段不超过 flowPageLimit 个桶的窗口；起点夹到保留期内，最多 PerpMaxPages 段。
// 返回币安写法的粒度（小写）、桶长与窗口。
func (s *Source) flowWindows(period string, from, to int64) (string, time.Duration, [][2]int64, error) {
	d, ok := ds.FlowPeriods[ds.NormalizeFlowPeriod(period)]
	if !ok {
		return "", 0, nil, fmt.Errorf("binance: unsupported flow period %q", period)
	}
	if floor := s.now().Add(-flowRetention + d).UnixMilli(); from < floor {
		from = floor
	}
	from -= from % d.Milliseconds()
	var out [][2]int64
	step := int64(flowPageLimit) * d.Milliseconds()
	for start := from; start < to && len(out) < ds.PerpMaxPages; start += step {
		out = append(out, [2]int64{start, min(start+step, to)})
	}
	return strings.ToLower(period), d, out, nil
}

// TakerVolume 返回 [from,to) 内已收盘的主动买卖量（币数），升序。
func (s *Source) TakerVolume(ctx context.Context, symbol, period string, from, to int64) ([]ds.TakerVolume, error) {
	p, d, wins, err := s.flowWindows(period, from, to)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []ds.TakerVolume
	seen := map[int64]bool{}
	for _, w := range wins {
		var rows []struct {
			Timestamp int64  `json:"timestamp"`
			BuyVol    string `json:"buyVol"`
			SellVol   string `json:"sellVol"`
		}
		q := fmt.Sprintf("/futures/data/takerlongshortRatio?symbol=%s&period=%s&startTime=%d&endTime=%d&limit=%d", symbol, p, w[0], w[1]-1, flowPageLimit)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Timestamp < w[0] || r.Timestamp >= w[1] || seen[r.Timestamp] || !ds.FlowBucketClosed(r.Timestamp, d, now) {
				continue
			}
			buy, err := strconv.ParseFloat(r.BuyVol, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: taker buy %q: %w", r.BuyVol, err)
			}
			sell, err := strconv.ParseFloat(r.SellVol, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: taker sell %q: %w", r.SellVol, err)
			}
			if tv, ok := ds.NewTakerVolume(r.Timestamp, buy, sell); ok {
				seen[r.Timestamp] = true
				out = append(out, tv)
			}
		}
	}
	slices.SortFunc(out, func(a, b ds.TakerVolume) int { return cmp.Compare(a.T, b.T) })
	return out, nil
}

// TopTraderPositionRatio 返回 [from,to) 内已收盘的大户持仓多空比，升序；
// 这个接口里的 longAccount/shortAccount 是大户多/空持仓占比（0–1）。
func (s *Source) TopTraderPositionRatio(ctx context.Context, symbol, period string, from, to int64) ([]ds.LongShort, error) {
	p, d, wins, err := s.flowWindows(period, from, to)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var out []ds.LongShort
	seen := map[int64]bool{}
	for _, w := range wins {
		var rows []struct {
			Timestamp      int64  `json:"timestamp"`
			LongAccount    string `json:"longAccount"`
			ShortAccount   string `json:"shortAccount"`
			LongShortRatio string `json:"longShortRatio"`
		}
		q := fmt.Sprintf("/futures/data/topLongShortPositionRatio?symbol=%s&period=%s&startTime=%d&endTime=%d&limit=%d", symbol, p, w[0], w[1]-1, flowPageLimit)
		if err := s.perpGet(ctx, q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Timestamp < w[0] || r.Timestamp >= w[1] || seen[r.Timestamp] || !ds.FlowBucketClosed(r.Timestamp, d, now) {
				continue
			}
			ratio, err := strconv.ParseFloat(r.LongShortRatio, 64)
			if err != nil {
				return nil, fmt.Errorf("binance: top ratio %q: %w", r.LongShortRatio, err)
			}
			if !ds.ValidRatio(ratio) {
				continue
			}
			pt := ds.LongShort{T: r.Timestamp, Ratio: ratio}
			longPct, lerr := strconv.ParseFloat(r.LongAccount, 64)
			shortPct, serr := strconv.ParseFloat(r.ShortAccount, 64)
			if lerr == nil && serr == nil && longPct >= 0 && longPct <= 1 && shortPct >= 0 && shortPct <= 1 {
				pt.LongPct, pt.ShortPct = &longPct, &shortPct
			}
			seen[r.Timestamp] = true
			out = append(out, pt)
		}
	}
	slices.SortFunc(out, func(a, b ds.LongShort) int { return cmp.Compare(a.T, b.T) })
	return out, nil
}
