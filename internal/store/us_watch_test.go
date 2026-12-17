package store

import (
	"slices"
	"testing"
	"time"
)

// U2：美股自选存在 stock_watch（kind=us），但 A 股的读路径一律看不到它：
// StockWatched（选股、广度、因子、我的今天、提醒、AI 等的来源）、补名、资讯“与我相关”的证券数。
func TestUSWatchIsolatedFromAShare(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if err := s.WatchStock(ctx, SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	before, err := s.StockWatched(ctx)
	if err != nil {
		t.Fatal(err)
	}
	beforeMissing, _ := s.MissingNameCodes(ctx, 100)
	beforeUniverse, _ := s.NewsMineUniverse(ctx)
	beforeCount, _ := s.StockWatchCount(ctx)
	for i, code := range []string{"AAPL", "BRK.B", "SPX"} {
		if err := s.WatchStock(ctx, SecUS, code, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.StockWatched(ctx)
	if err != nil || len(after) != len(before) || after[0].Code != "600519" {
		t.Fatalf("加了美股自选后 StockWatched 变了：%+v err=%v", after, err)
	}
	for _, w := range after {
		if w.Kind == SecUS {
			t.Fatalf("StockWatched 不应返回美股：%+v", w)
		}
	}
	if missing, _ := s.MissingNameCodes(ctx, 100); !slices.Equal(missing, beforeMissing) || slices.Contains(missing, "AAPL") {
		t.Fatalf("A 股补名不应包含美股代码：%v", missing)
	}
	if n, _ := s.NewsMineUniverse(ctx); n != beforeUniverse {
		t.Fatalf("资讯“与我相关”的证券数不应计入美股：%d → %d", beforeUniverse, n)
	}
	if n, _ := s.StockWatchCount(ctx); n != beforeCount {
		t.Fatalf("上手引导的自选数不应计入美股：%d → %d", beforeCount, n)
	}
	us, err := s.IntlWatched(ctx, SecUS)
	if err != nil || len(us) != 3 || us[0].Code != "SPX" || us[2].Code != "AAPL" || us[0].Kind != SecUS {
		t.Fatalf("IntlWatched = %+v err=%v", us, err)
	}
	if err := s.UnwatchStock(ctx, SecUS, "SPX"); err != nil {
		t.Fatal(err)
	}
	if us, _ := s.IntlWatched(ctx, SecUS); len(us) != 2 {
		t.Fatalf("移出后应剩 2 只：%+v", us)
	}
	// 备份恢复：美股自选按美股代码校验，不让整份备份因为它被拒
	if !validWorkspaceWatch(SecUS, "BRK.B") || validWorkspaceWatch(SecUS, "600519") || validWorkspaceWatch(SecUS, "aapl") {
		t.Fatal("美股自选的备份校验不对")
	}
}

// U2：本地美股清单搜索（两种引擎都要能跑）：代码完全相同排最前，其次代码前缀，再是名称；% 与 _ 按字面匹配；不含退市。
func TestSearchIntlSecurities(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	rows := []IntlSecurity{
		{Market: "US", Symbol: "AAPL", NameCN: "苹果", NameEN: "Apple Inc.", Type: "stock"},
		{Market: "US", Symbol: "AAP", NameEN: "Advance Auto Parts Inc.", Type: "stock"},
		{Market: "US", Symbol: "APLE", NameEN: "Apple Hospitality REIT", Type: "stock"},
		{Market: "US", Symbol: "PINE", NameCN: "苹果园", NameEN: "Pine 100% Fund", Type: "etf"},
		{Market: "US", Symbol: "OLDA", NameCN: "苹果旧股", Type: "stock", Delisted: true},
		{Market: "US", Symbol: "AAPB", NameCN: "2倍做多苹果ETF", Type: "etf"},
	}
	if _, err := s.UpsertIntlSecurities(ctx, rows, now); err != nil {
		t.Fatal(err)
	}
	codes := func(q string) []string {
		got, err := s.SearchIntlSecurities(ctx, "US", q, 10)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		out := []string{}
		for _, it := range got {
			out = append(out, it.Symbol)
		}
		return out
	}
	if got := codes("aap"); !slices.Equal(got, []string{"AAP", "AAPB", "AAPL"}) {
		t.Fatalf("aap = %v，想要代码完全相同的 AAP 在前", got)
	}
	if got := codes("apple"); !slices.Equal(got, []string{"AAPL", "APLE"}) {
		t.Fatalf("apple = %v，英文名不分大小写", got)
	}
	if got := codes("苹果"); !slices.Equal(got, []string{"AAPL", "PINE", "AAPB"}) {
		t.Fatalf("苹果 = %v，中文名完全相同的在前、前缀其次、包含最后，不含退市", got)
	}
	if got := codes("%"); !slices.Equal(got, []string{"PINE"}) {
		t.Fatalf("%% 应按字面匹配：%v", got)
	}
	if got := codes("_"); len(got) != 0 {
		t.Fatalf("_ 应按字面匹配：%v", got)
	}
	if got := codes("  "); len(got) != 0 {
		t.Fatalf("空查询：%v", got)
	}
}
