package okx

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	ds "market-thermometer/internal/datasource"
)

var _ ds.TakerVolumeSource = (*Source)(nil)
var _ ds.TopTraderPositionSource = (*Source)(nil)

// v8-G5：合约主动买卖量 /api/v5/rubik/stat/taker-volume-contract（unit=0 币数），
// 大户持仓多空比 /api/v5/rubik/stat/contracts/long-short-position-ratio-contract-top-trader。
// 列序依据（2026-12-21 查证）：OKX API v5 官方文档 https://www.okx.com/docs-v5/zh/ 中
// GET /api/v5/rubik/stat/taker-volume-contract 的“返回参数”写明“返回值数组顺序分别为是：[ts, sellVol, buyVol]”，
// 返回示例逐列注释为 timestamp / taker sell volume / taker buy volume；英文版同一家族接口写的是
// “The return value array order is: [ts,sellVol,buyVol]”。旁证：与币安同一小时的买卖比取对数，96 小时相关系数 0.71，
// 列序反过来则不相关。交易所日后若改了顺序，同步时的方向一致率自检（job.checkTakerAgreement）会在日志里告警。
// 实测（2026-12-21）：
//   - 最新一桶未收盘，数值还会变，只留已收盘的桶；
//   - 1D 粒度的历史桶会回 "0","0"，卖出量为 0 的桶丢掉，不用 0 冒充；
//   - 1H 粒度 60 天前有数据、80 天前为空；每页最多 100 条，按 end 向前翻页，沿用 rubik 500ms 限速。

const rubikFlowLimit = 100

// rubikFlowRows 按 end 向前翻页取 [from,to) 内已收盘的行（每行至少 minCols 列，第 0 列为毫秒时间），升序去重。
func (s *Source) rubikFlowRows(ctx context.Context, path func(end int64) string, period string, from, to int64, minCols int) ([]flowRow, error) {
	d, ok := ds.FlowPeriods[ds.NormalizeFlowPeriod(period)]
	if !ok {
		return nil, fmt.Errorf("okx: unsupported flow period %q", period)
	}
	now := s.now()
	var out []flowRow
	seen := map[int64]bool{}
	for page, end := 0, to; end > from && page < ds.PerpMaxPages; page++ {
		data, err := s.fetch(ctx, path(end), rubikPace)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			break
		}
		oldest := end
		for _, raw := range data {
			var row []string
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, fmt.Errorf("okx: flow decode %s: %w", raw, err)
			}
			if len(row) < minCols {
				return nil, fmt.Errorf("okx: flow row %s", raw)
			}
			t, err := strconv.ParseInt(row[0], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("okx: flow time %q: %w", row[0], err)
			}
			oldest = min(oldest, t)
			if t < from || t >= to || t >= end || seen[t] || !ds.FlowBucketClosed(t, d, now) {
				continue
			}
			seen[t] = true
			out = append(out, flowRow{t: t, cols: row[1:]})
		}
		if len(data) < rubikFlowLimit || oldest <= from || oldest >= end {
			break
		}
		end = oldest
	}
	slices.SortFunc(out, func(a, b flowRow) int { return cmp.Compare(a.t, b.t) })
	return out, nil
}

type flowRow struct {
	t    int64
	cols []string
}

// TakerVolume 返回 [from,to) 内已收盘的合约主动买卖量（币数），升序。
func (s *Source) TakerVolume(ctx context.Context, symbol, period string, from, to int64) ([]ds.TakerVolume, error) {
	p := ds.NormalizeFlowPeriod(period)
	inst := PerpInstID(symbol)
	rows, err := s.rubikFlowRows(ctx, func(end int64) string {
		return fmt.Sprintf("/api/v5/rubik/stat/taker-volume-contract?instId=%s&period=%s&unit=0&begin=%d&end=%d&limit=%d", inst, p, from, end, rubikFlowLimit)
	}, p, from, to, 3)
	if err != nil {
		return nil, err
	}
	out := make([]ds.TakerVolume, 0, len(rows))
	for _, r := range rows {
		sell, err := strconv.ParseFloat(r.cols[0], 64)
		if err != nil {
			return nil, fmt.Errorf("okx: taker sell %q: %w", r.cols[0], err)
		}
		buy, err := strconv.ParseFloat(r.cols[1], 64)
		if err != nil {
			return nil, fmt.Errorf("okx: taker buy %q: %w", r.cols[1], err)
		}
		if tv, ok := ds.NewTakerVolume(r.t, buy, sell); ok {
			out = append(out, tv)
		}
	}
	return out, nil
}

// TopTraderPositionRatio 返回 [from,to) 内已收盘的大户持仓多空比，升序；OKX 只给比值，占比置 nil（不用 0 冒充）。
func (s *Source) TopTraderPositionRatio(ctx context.Context, symbol, period string, from, to int64) ([]ds.LongShort, error) {
	p := ds.NormalizeFlowPeriod(period)
	inst := PerpInstID(symbol)
	rows, err := s.rubikFlowRows(ctx, func(end int64) string {
		return fmt.Sprintf("/api/v5/rubik/stat/contracts/long-short-position-ratio-contract-top-trader?instId=%s&period=%s&begin=%d&end=%d&limit=%d", inst, p, from, end, rubikFlowLimit)
	}, p, from, to, 2)
	if err != nil {
		return nil, err
	}
	out := make([]ds.LongShort, 0, len(rows))
	for _, r := range rows {
		ratio, err := strconv.ParseFloat(r.cols[0], 64)
		if err != nil {
			return nil, fmt.Errorf("okx: top ratio %q: %w", r.cols[0], err)
		}
		if ds.ValidRatio(ratio) {
			out = append(out, ds.LongShort{T: r.t, Ratio: ratio})
		}
	}
	return out, nil
}
