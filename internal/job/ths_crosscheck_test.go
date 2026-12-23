package job

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// errStocks 是每次都返回同一个错误的个股数据源（模拟没配 Key 的参考源）。
type errStocks struct {
	name string
	err  error
}

func (s *errStocks) Name() string                                   { return s.name }
func (s *errStocks) ListStocks(context.Context) ([]ds.Stock, error) { return nil, ds.ErrNotSupported }
func (s *errStocks) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	return nil, s.err
}

// T2：同时提供专题数据集的个股数据源插件只作参考源：参与交叉核对（标 reference），没配 Key 时整条不出现；
// 补缺只插入本地缺的交易日并记来源，不覆盖已有数据；不在 stocks.sources 里也能被一键补缺找到。
func TestCrossCheckReferenceSources(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 10, 20, 0, 0, 0, ds.Shanghai)
	cal := []string{"2026-06-22", "2026-06-23", "2026-06-24", "2026-06-25", "2026-06-26", "2026-06-29", "2026-06-30",
		"2026-07-01", "2026-07-02", "2026-07-03", "2026-07-06", "2026-07-07", "2026-07-08", "2026-07-09", "2026-07-10"}
	p, err := st.ActiveParams(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var days []engine.Day
	for _, d := range cal {
		days = append(days, engine.Day{Date: d})
	}
	if err := st.ReplaceScores(ctx, market.CN.ID, p.Version(), days); err != nil {
		t.Fatal(err)
	}
	bars := func(skip string, bump float64) []ds.StockBar {
		var out []ds.StockBar
		for i, d := range cal {
			if d != skip {
				out = append(out, ds.StockBar{Date: d, Close: 10 + float64(i)/10 + bump, Mult: 1})
			}
		}
		return out
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": bars("2026-06-25", 0)}); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	primary := &srcStocks{name: "tdx", bars: map[string][]ds.StockBar{"600000": bars("2026-06-25", 0)}}
	ref := &srcStocks{name: "ths-ref-test", bars: map[string][]ds.StockBar{"600000": bars("", 0)}}
	nokey := &errStocks{name: "ths-nokey-test", err: fmt.Errorf("填写 Key 后启用：%w", ext.ErrNotConfigured)}
	other := &srcStocks{name: "plain-stock-test"} // 只是个股插件、不提供数据集：不当参考源
	noDataset := func(ds.Env) (ds.DatasetSource, error) { return nil, fmt.Errorf("unused") }
	for _, s := range []ds.StockSource{ref, nokey, other} {
		ds.UpsertStock(s.Name(), func(ds.Env) (ds.StockSource, error) { return s, nil })
		t.Cleanup(func() { ds.UnregisterStock(s.Name()) })
	}
	for _, name := range []string{ref.name, nokey.name} {
		ds.UpsertDataset(name, noDataset)
		t.Cleanup(func() { ds.UnregisterDataset(name) })
	}
	r := NewRunner(st, hub, market.CN, now)
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{primary}, 1)
	refs := r.referenceStockSources(ctx)
	if len(refs) != 2 || refs[0].Name() != "ths-nokey-test" || refs[1].Name() != "ths-ref-test" {
		t.Fatalf("参考源只取同时提供数据集、且不在主顺序里的：%v", refs)
	}
	if _, _, err := r.begin(t.Context(), "crosscheck"); err != nil {
		t.Fatal(err)
	}
	if err := r.crossCheck(ctx, []string{"600000"}); err != nil {
		t.Fatal(err)
	}
	var res CrossCheckResult
	if ok, err := st.LoadJSON(ctx, SettingCrossCheck, &res); !ok || err != nil {
		t.Fatalf("load: %v %v", ok, err)
	}
	if len(res.Sources) != 2 || res.Sources[0].Source != "tdx" || res.Sources[0].Reference {
		t.Fatalf("主源在前、没配 Key 的参考源不出现：%+v", res.Sources)
	}
	rs := res.Sources[1]
	if rs.Source != "ths-ref-test" || !rs.Reference || rs.OnlySource != 1 || rs.Codes != 1 {
		t.Fatalf("参考源核对出本地缺的一天：%+v", rs)
	}
	issue := CrossCheckIssues(&res)
	if issue.GapSource != "ths-ref-test" || len(issue.GapCodes) != 1 {
		t.Fatalf("可以用参考源一键补缺：%+v", issue)
	}
	n, err := r.gapFill(ctx, refs[1], []string{"600000"})
	if err != nil || n != 1 {
		t.Fatalf("补缺只插入缺的那一天：%d %v", n, err)
	}
	local, _ := st.StockBars(ctx, "600000", "")
	if len(local) != len(cal) {
		t.Fatalf("补缺后日线齐全：%d", len(local))
	}
}
