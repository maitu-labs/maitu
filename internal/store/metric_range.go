package store

import (
	"context"
	"slices"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// LoadMetricRange 读取指定日期范围内按来源优先级合并的本地日线。
func LoadMetricRange(ctx context.Context, st *Store, metric ds.MetricID, route []string, cov []Coverage, from, to string) ([]ds.Point, string, error) {
	return st.metricRange(ctx, metric, MetricSourceOrder(metric, route, cov, from, to), from, to, nil)
}

func (st *Store) metricRange(ctx context.Context, metric ds.MetricID, order []string, from, to string, valid func(float64) bool) ([]ds.Point, string, error) {

	if len(order) == 0 {
		return nil, "", nil
	}
	if len(order) == 1 && valid == nil {
		pts, err := st.Series(ctx, metric, order[0], from, to)
		return pts, order[0], err
	}

	byDate := make(map[string]float64)
	var primary string
	for _, source := range slices.Backward(order) {
		pts, err := st.Series(ctx, metric, source, from, to)
		if err != nil {
			return nil, "", err
		}
		if len(pts) > 0 {
			primary = source
		}
		for _, pt := range pts {
			if valid != nil && !valid(pt.Value) {
				continue
			}
			byDate[pt.Date] = pt.Value
		}
	}
	merged := make([]ds.Point, 0, len(byDate))
	for date, value := range byDate {
		merged = append(merged, ds.Point{Date: date, Value: value})
	}
	slices.SortFunc(merged, func(a, b ds.Point) int { return strings.Compare(a.Date, b.Date) })
	return merged, primary, nil
}

// MetricSourceOrder 返回参与历史序列合并的来源，首项优先级最高。
func MetricSourceOrder(metric ds.MetricID, route []string, cov []Coverage, from, to string) []string {
	available := make(map[string]bool)
	for _, c := range cov {
		if metric == ds.CNHS300PE && c.Source == ds.HS300PEFallbackSource {
			continue
		}
		if c.Metric == metric && (from == "" || c.Last >= from) && (to == "" || c.First <= to) {
			available[c.Source] = true
		}
	}
	var order []string
	for _, priorities := range [][]string{route, {"csindex", "eastmoney", "tencent", "tdx", ds.HS300PEFallbackSource, ds.HS300TREstimatedSource}} {
		for _, source := range priorities {
			if available[source] {
				order = append(order, source)
				delete(available, source)
			}
		}
	}
	var remaining []string
	for source := range available {
		remaining = append(remaining, source)
	}
	slices.Sort(remaining)
	return append(order, remaining...)
}
