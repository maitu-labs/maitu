package job

import (
	"math"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestCompareOpen(t *testing.T) {
	for _, tc := range []struct {
		triggers int
		late     float64
		want     string
	}{
		{29, -1, "few"}, {30, -1, "stable"}, {30, 1, "unstable"}, {30, 0, "unstable"},
	} {
		var windows []openWindow
		bars, ext := map[string]ds.StockBar{}, map[string]ds.StockExt{}
		bars["prev"] = ds.StockBar{Close: 100}
		start := time.Date(2025, 1, 1, 0, 0, 0, 0, ds.Shanghai)
		for i := range tc.triggers * 3 {
			d := start.AddDate(0, 0, i).Format(time.DateOnly)
			move, gap := 0.0, 0.0
			if i%3 == 2 {
				move, gap = -1, -1
				if i >= 60 {
					gap = tc.late
				}
			}
			windows = append(windows, openWindow{"prev", d, move})
			bars[d] = ds.StockBar{Close: 50, Mult: 2}
			ext[d] = ds.StockExt{Open: (100 + gap) / 2, Volume: 100}
		}
		var r OvernightResult
		compareOpen(&r, windows, bars, ext, start.AddDate(0, 0, 60).Format(time.DateOnly), false)
		if r.Status != tc.want || r.Count != tc.triggers || len(r.Recent) != 5 || r.Recent[0].Date != r.End {
			t.Fatalf("expected %s, got %+v", tc.want, r)
		}
		if tc.want == "stable" && (r.Test != 10 || math.Abs(r.Gap+1) > 1e-8 || r.Normal != 0 || r.Day <= 0 || r.GroupMAE != 0 || r.BaseMAE < 0.99) {
			t.Fatalf("除权缺口、收盘及误差不对 %+v", r)
		}
	}
}

func TestOpenExcluded(t *testing.T) {
	bars := map[string]ds.StockBar{"a": {Close: 100}, "b": {Close: 50, Mult: 2}}
	ext := map[string]ds.StockExt{"b": {Open: 52, Volume: 0}}
	var r OvernightResult
	compareOpen(&r, []openWindow{{"a", "b", 1}, {"x", "b", 2}, {"a", "b", -2}}, bars, ext, "a", true)
	if r.MissingBar != 1 || r.MissingOpen != 1 || r.Count != 0 {
		t.Fatalf("缺连续昨收或无成交要剔除 %+v", r)
	}
	p, g := map[string]float64{"a": 100}, map[string]float64{"b": 101}
	if _, ok := singleNDX("a", "b", p, g, 0.003); ok {
		t.Fatal("不能拼接两端")
	}
	g["a"] = 100
	if n, ok := singleNDX("a", "b", p, g, 0.003); !ok || n < 1 {
		t.Fatal("完整来源可回落")
	}
	p["b"] = 102
	if _, ok := singleNDX("a", "b", p, g, 0.003); ok {
		t.Fatal("两源分歧过大不应计入")
	}
}
