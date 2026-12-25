package job

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// refExtStocks 是带开高低扩展字段的参考源（模拟同花顺 ths-finance 的 stocks.bars 顺带返回 ext）。
type refExtStocks struct {
	srcStocks
	mu    sync.Mutex
	ext   map[string][]ds.StockExt
	taken map[string][]ds.StockExt
}

func (s *refExtStocks) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	all, err := s.srcStocks.Bars(ctx, code, from, to)
	if err != nil {
		return nil, err
	}
	var out []ds.StockBar
	for _, b := range all {
		if to == "" || b.Date <= to {
			out = append(out, b)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken == nil {
		s.taken = map[string][]ds.StockExt{}
	}
	var rows []ds.StockExt
	for _, e := range s.ext[code] {
		if e.Date >= from && (to == "" || e.Date <= to) {
			rows = append(rows, e)
		}
	}
	if !ds.ReturnRequestExt(ctx, rows) {
		s.taken[code] = append(s.taken[code], rows...)
	}
	return out, nil
}

func (s *refExtStocks) TakeExt() map[string][]ds.StockExt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.taken
	s.taken = nil
	return out
}

func TestValidCrossPoints(t *testing.T) {
	got, err := ValidCrossPoints([]CrossPoint{{"600001", "2019-06-20"}, {"600000", "2019-06-19"}, {"600001", "2019-06-20"}})
	if err != nil || len(got) != 2 || got[0].Code != "600000" {
		t.Fatalf("去重并排序：%v %v", got, err)
	}
	for _, bad := range [][]CrossPoint{nil, {{"60000", "2019-06-19"}}, {{"600000", "2019/06/19"}}, make([]CrossPoint, 51)} {
		if _, err := ValidCrossPoints(bad); err == nil {
			t.Fatalf("应拒绝：%v", bad)
		}
	}
}

func TestDecideOHLCFill(t *testing.T) {
	c := 10.0
	p := CrossPoint{"600000", "2019-06-19"}
	bar := &ds.StockBar{Date: p.Date, Close: 10, Mult: 1}
	good := &ds.StockExt{Date: p.Date, Open: 9.5, High: 10.2, Low: 9.4, Volume: 1e6}
	cases := []struct {
		name string
		lp   localPoint
		bar  *ds.StockBar
		ext  *ds.StockExt
		ok   bool
		want string
	}{
		{"可以补", localPoint{close: &c}, bar, good, true, "一致"},
		{"本地没有这一天", localPoint{}, bar, good, false, "本地没有"},
		{"本地已有开高低", localPoint{close: &c, hasOHLC: true}, bar, good, false, "不覆盖"},
		{"来源没有", localPoint{close: &c}, nil, nil, false, "来源没有"},
		{"收盘价不一致", localPoint{close: &c}, &ds.StockBar{Date: p.Date, Close: 10.01}, good, false, "收盘价不一致"},
		{"高价低于收盘价", localPoint{close: &c}, bar, &ds.StockExt{Date: p.Date, Open: 9.5, High: 9.9, Low: 9.4}, false, "不自洽"},
		{"开盘价缺失", localPoint{close: &c}, bar, &ds.StockExt{Date: p.Date, High: 10.2, Low: 9.4}, false, "不自洽"},
	}
	for _, tc := range cases {
		d := decideOHLCFill(p, tc.lp, tc.bar, tc.ext)
		if d.OK != tc.ok || !strings.Contains(d.Reason, tc.want) {
			t.Fatalf("%s：%+v", tc.name, d)
		}
	}
}

// T3 收尾：指定日期核对不受 365 天窗口限制；按点补开高低只补本地只有收盘价、来源收盘价一致的日子，不覆盖已有开高低。
func TestCrossCheckPointsAndFill(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 18, 20, 0, 0, 0, ds.Shanghai)
	const d1, d2, d3 = "2019-06-19", "2019-06-20", "2019-06-21"
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600001", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	// 本地：600000 的 d1、d2 只有收盘价（d2 另有开高低），600001 的 d1 只有收盘价。
	if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{
		"600000": {{Date: d1, Close: 10, Mult: 1}, {Date: d2, Close: 11, Mult: 1}},
		"600001": {{Date: d1, Close: 20, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: d2, Open: 10.5, High: 11.2, Low: 10.4, Volume: 5e5}}}); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	primary := &srcStocks{name: "tdx", bars: map[string][]ds.StockBar{"600000": {{Date: d2, Close: 11, Mult: 1}}}}
	ref := &refExtStocks{srcStocks: srcStocks{name: "ths-points-test", bars: map[string][]ds.StockBar{
		"600000": {{Date: d1, Close: 10, Mult: 1}, {Date: d2, Close: 11, Mult: 1}, {Date: d3, Close: 12, Mult: 1}},
		"600001": {{Date: d1, Close: 20.5, Mult: 1}},
	}}, ext: map[string][]ds.StockExt{
		"600000": {{Date: d1, Open: 9.5, High: 10.2, Low: 9.4, Volume: 1e6, Amount: 1e7}, {Date: d2, Open: 1, High: 99, Low: 1, Volume: 1}},
		"600001": {{Date: d1, Open: 20, High: 21, Low: 19.9, Volume: 1e6}},
	}}
	ds.UpsertStock(ref.Name(), func(ds.Env) (ds.StockSource, error) { return ref, nil })
	t.Cleanup(func() { ds.UnregisterStock(ref.Name()) })
	ds.UpsertDataset(ref.Name(), func(ds.Env) (ds.DatasetSource, error) { return nil, nil })
	t.Cleanup(func() { ds.UnregisterDataset(ref.Name()) })
	r := NewRunner(st, hub, market.CN, now)
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{primary}, 1)
	points := []CrossPoint{{"600000", d1}, {"600000", d2}, {"600000", d3}, {"600001", d1}}
	if _, _, err := r.begin(t.Context(), "crosscheck"); err != nil {
		t.Fatal(err)
	}
	if err := r.crossCheckPoints(ctx, points); err != nil {
		t.Fatal(err)
	}
	var res CrossPointsResult
	if ok, err := st.LoadJSON(ctx, SettingCrossCheckPoints, &res); !ok || err != nil {
		t.Fatalf("load: %v %v", ok, err)
	}
	got := map[string]PointCheck{}
	for _, c := range res.Checks {
		got[c.Src+" "+c.Code+" "+c.Date] = c
	}
	want := map[string]string{
		"tdx 600000 " + d1:             PointSourceMissing,
		"tdx 600000 " + d2:             PointMatch,
		"ths-points-test 600000 " + d1: PointMatch,
		"ths-points-test 600000 " + d3: PointLocalMissing,
		"ths-points-test 600001 " + d1: PointCloseDiff,
	}
	for k, w := range want {
		if got[k].Status != w {
			t.Fatalf("%s：想要 %s，实际 %+v", k, w, got[k])
		}
	}
	if c := got["ths-points-test 600000 "+d1]; !c.Reference || c.High == nil || *c.High != 10.2 || c.LocalOHLC {
		t.Fatalf("参考源给出这一天的开高低：%+v", c)
	}
	if c := got["tdx 600000 "+d2]; c.High != nil || c.Reference {
		t.Fatalf("主数据源不取扩展字段：%+v", c)
	}
	if !got["ths-points-test 600000 "+d2].LocalOHLC {
		t.Fatal("本地 d2 已有开高低")
	}
	// 日常核对的结果不受影响。
	if ok, _ := st.LoadJSON(ctx, SettingCrossCheck, &CrossCheckResult{}); ok {
		t.Fatal("指定日期核对不写日常核对的结果")
	}

	n, err := r.ohlcFillPoints(ctx, ref, points)
	if err != nil || n != 1 {
		t.Fatalf("只补 600000 的 d1：%d %v", n, err)
	}
	ext, _ := st.StockExt(ctx, "600000")
	byDate := map[string]ds.StockExt{}
	for _, e := range ext {
		byDate[e.Date] = e
	}
	if e := byDate[d1]; e.Open != 9.5 || e.High != 10.2 || e.Low != 9.4 || e.Volume != 1e6 {
		t.Fatalf("d1 补上来源的开高低：%+v", e)
	}
	if e := byDate[d2]; e.High != 11.2 {
		t.Fatalf("d2 已有开高低，不覆盖：%+v", e)
	}
	if ext1, _ := st.StockExt(ctx, "600001"); len(ext1) != 0 && ext1[0].High > 0 {
		t.Fatalf("收盘价不一致的不补：%+v", ext1)
	}
	bars, _ := st.StockBars(ctx, "600000", "")
	if len(bars) != 2 || bars[0].Close != 10 {
		t.Fatalf("收盘价不动、不插新日线：%+v", bars)
	}
	if _, err := r.StartOHLCFillPoints("tdx", points); err == nil {
		t.Fatal("按点补开高低只接受参考数据源")
	}
}
