package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/cninfo"
	"market-thermometer/internal/datasource/research"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type fakeResearch struct {
	reports atomic.Int32
	slow    chan struct{}
	failQA  bool
	lhbDays map[string]int
	mu      sync.Mutex
	lhbAsk  []string
}

func (f *fakeResearch) Reports(ctx context.Context, code string, _ int) (research.ReportsResult, error) {
	f.reports.Add(1)
	if f.slow != nil {
		<-f.slow
	}
	return research.ReportsResult{Source: "eastmoney", Items: []research.Report{{Date: "2026-12-01", Title: "研报", Org: "某证券"}}}, nil
}
func (f *fakeResearch) QA(context.Context, string, int) (research.QAResult, error) {
	if f.failQA {
		return research.QAResult{}, errors.New("http 403")
	}
	return research.QAResult{Source: "cninfo_irm"}, nil
}
func (f *fakeResearch) StockLHB(context.Context, string, int) ([]research.LHBRecord, error) {
	return []research.LHBRecord{}, nil
}
func (f *fakeResearch) MarketLHBOn(_ context.Context, date string) (research.MarketLHB, error) {
	f.mu.Lock()
	f.lhbAsk = append(f.lhbAsk, date)
	f.mu.Unlock()
	return research.MarketLHB{Date: date, Source: "eastmoney", Total: f.lhbDays[date]}, nil
}
func (f *fakeResearch) SocialFinancing(context.Context) (research.SocialFinancing, error) {
	return research.SocialFinancing{}, errors.New("人民银行索引页结构变化")
}
func (f *fakeResearch) PMI(context.Context) (research.PMI, error) {
	return research.PMI{Period: "2026-11", Manufacturing: 49.4}, nil
}
func (f *fakeResearch) LPR(context.Context, int) ([]research.LPRPoint, error) {
	return []research.LPRPoint{{Date: "2026-11-20", OneYear: 3}}, nil
}
func (f *fakeResearch) TreasuryCurve(context.Context) (research.YieldCurve, error) {
	return research.YieldCurve{Date: "2026-12-04"}, nil
}
func (f *fakeResearch) Announcements(context.Context, string, int) ([]cninfo.Announcement, error) {
	return []cninfo.Announcement{{ID: "1", Code: "600519", Title: "公告"}}, nil
}

func seedCYQStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "rd.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var bars []ds.StockBar
	ext := map[string][]ds.StockExt{}
	day := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		d := day.AddDate(0, 0, i).Format(time.DateOnly)
		c := 100 + 10*math.Sin(float64(i)/9)
		mult := 1.0
		if i == 60 {
			mult = 1.05 // 除权日
		}
		bars = append(bars, ds.StockBar{Date: d, Close: c, Mult: mult})
		e := ds.StockExt{Date: d, Open: c, High: c * 1.02, Low: c * 0.98, Volume: 2e6, Amount: 2e6 * c}
		if i%10 == 0 {
			mv := c * 1e8 // 流通股本 1 亿股，只有部分日子有流通市值
			e.FloatMV = &mv
		}
		ext["600519"] = append(ext["600519"], e)
	}
	if err := st.SaveStockBars(ctx, "seed", map[string][]ds.StockBar{"600519": bars, "510300": bars}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestResearchDataCYQ(t *testing.T) {
	st := seedCYQStore(t)
	r := NewResearchData(st, &fakeResearch{})
	res, err := r.CYQ(t.Context(), "600519")
	if err != nil {
		t.Fatal(err)
	}
	if res.Days != 120 || res.ProfitRatio < 0 || res.ProfitRatio > 1 || res.AvgCost <= 0 || len(res.Buckets) == 0 || res.Window != cyqWindow {
		t.Fatalf("cyq=%+v", res)
	}
	// 换手率 = 2e6 / 1e8 = 2%：窗口累计（不含播种日）约 119 × 2%
	if math.Abs(res.WindowTurnover-119*2) > 1e-6 {
		t.Fatalf("window turnover=%v", res.WindowTurnover)
	}
	if _, err := r.CYQ(t.Context(), "510300"); err == nil {
		t.Fatal("基金应不可用")
	}
	if _, err := r.CYQ(t.Context(), "000002"); err == nil {
		t.Fatal("无数据应报错")
	}
}

func TestParseResearchParts(t *testing.T) {
	if p, err := ParseResearchParts(""); err != nil || len(p) != 1 || p[0] != PartCYQ {
		t.Fatalf("default=%v %v", p, err)
	}
	if p, err := ParseResearchParts("reports, qa,reports"); err != nil || fmt.Sprint(p) != "[reports qa]" {
		t.Fatalf("p=%v %v", p, err)
	}
	if _, err := ParseResearchParts("cyq,secrets"); err == nil {
		t.Fatal("非白名单应报错")
	}
}

func TestResearchDataPartsCacheAndIsolation(t *testing.T) {
	st := seedCYQStore(t)
	src := &fakeResearch{failQA: true}
	r := NewResearchData(st, src)
	out := r.StockExt(t.Context(), "600519", []string{PartCYQ, PartReports, PartQA, PartLHB, PartAnnouncements})
	if len(out) != 5 || !out[PartCYQ].Available || !out[PartReports].Available || out[PartQA].Available || out[PartQA].Error == "" || !out[PartLHB].Available || !out[PartAnnouncements].Available {
		t.Fatalf("out=%+v", out)
	}
	again := r.StockExt(t.Context(), "600519", []string{PartReports, PartQA})
	if !again[PartReports].Cached || src.reports.Load() != 1 {
		t.Fatalf("应命中缓存: %+v calls=%d", again[PartReports], src.reports.Load())
	}
	if !again[PartQA].Cached || again[PartQA].Available {
		t.Fatalf("失败应短负缓存: %+v", again[PartQA])
	}
	// 负缓存过期后重试
	r.now = func() time.Time { return time.Now().Add(2 * negativeTTL) }
	src.failQA = false
	if res := r.StockExt(t.Context(), "600519", []string{PartQA})[PartQA]; !res.Available {
		t.Fatalf("负缓存过期后应重试成功: %+v", res)
	}
}

func TestResearchDataSingleflightAndSlowSource(t *testing.T) {
	st := seedCYQStore(t)
	src := &fakeResearch{slow: make(chan struct{})}
	r := NewResearchData(st, src)
	r.partTTL = 50 * time.Millisecond
	var wg sync.WaitGroup
	results := make([]PartResult, 5)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = r.StockExt(context.Background(), "600519", []string{PartReports})[PartReports]
		}(i)
	}
	wg.Wait()
	for _, res := range results {
		if res.Available || res.Error == "" {
			t.Fatalf("慢源应超时降级: %+v", res)
		}
	}
	if src.reports.Load() != 1 {
		t.Fatalf("并发请求应合并为一次抓取, calls=%d", src.reports.Load())
	}
	// 调用方取消不影响共享抓取：后台完成后写入缓存
	close(src.slow)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if res := r.StockExt(context.Background(), "600519", []string{PartReports})[PartReports]; res.Available {
			if src.reports.Load() != 1 {
				t.Fatalf("calls=%d", src.reports.Load())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("后台抓取完成后应命中缓存")
}

func TestResearchDataMacroAndDragonTiger(t *testing.T) {
	st := seedCYQStore(t)
	src := &fakeResearch{lhbDays: map[string]int{"2026-12-03": 80}}
	r := NewResearchData(st, src)
	m := r.Macro(t.Context())
	if len(m) != 4 || m["socialFinancing"].Available || !m["pmi"].Available || !m["lpr"].Available || !m["treasuryCurve"].Available {
		t.Fatalf("macro=%+v", m)
	}
	res := r.DragonTiger(t.Context(), "2026-12-04")
	got, ok := res.Data.(research.MarketLHB)
	if !ok || got.Date != "2026-12-03" || got.Total != 80 {
		t.Fatalf("当日为空应回退前一交易日: %+v", res)
	}
	if fmt.Sprint(src.lhbAsk) != "[2026-12-04 2026-12-03]" {
		t.Fatalf("asks=%v", src.lhbAsk)
	}
}

func TestResearchCacheEviction(t *testing.T) {
	r := NewResearchData(nil, &fakeResearch{})
	r.maxKeys = 3
	for i := 0; i < 5; i++ {
		r.store(fmt.Sprintf("k%d", i), cacheEntry{expires: time.Now().Add(time.Hour)})
	}
	if len(r.cache) != 3 || len(r.order) != 3 {
		t.Fatalf("cache=%d order=%d", len(r.cache), len(r.order))
	}
	if _, ok := r.cache["k0"]; ok {
		t.Fatal("最旧条目应被淘汰")
	}
}
