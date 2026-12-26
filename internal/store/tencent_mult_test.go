package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestTencentRevisitKeepsVerifiedMultiplier(t *testing.T) {
	ctx := t.Context()
	st := openTemp(t)
	const code = "002466"
	const date = "2019-12-26"
	write := func(source string, close, mult float64) {
		t.Helper()
		if err := st.SaveStockBars(ctx, source, map[string][]ds.StockBar{code: {{Date: date, Close: close, Mult: mult}}}); err != nil {
			t.Fatal(err)
		}
	}
	write("tdx", 26.90, 1.188439)
	write("tencent", 26.90, 1)
	bars, err := st.StockBars(ctx, code, "")
	if err != nil || len(bars) != 1 || bars[0].Mult != 1.188439 {
		t.Fatalf("腾讯缺配股说明，不能把已经核过的乘数冲回 1: %v %v", bars, err)
	}
	write("tdx", 26.90, 1)
	bars, err = st.StockBars(ctx, code, "")
	if err != nil || len(bars) != 1 || bars[0].Mult != 1 {
		t.Fatalf("不应阻止主源修订: %v %v", bars, err)
	}
}

// 旧库没有待办记录。价格、交易日期和来源都要在写事务里核实，暂停期间的除权仍可跨自然日。
func TestTencentMultiplierOldDB(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.duck.Exec(`INSERT INTO stock_bar(code,d,close,mult,source) VALUES
 ('600000',20240102,8,1,'tdx'),('600000',20240320,4,1,'tencent'),
 ('600000',20240321,5,1,'tencent'),('600000',20240322,6,1,'tencent'),
 ('600000',20240325,7,1,'csv'),('600000',20240326,8,1.1,'tencent'),
 ('510300',20240320,4,1,'tencent')`); err != nil {
		t.Fatal(err)
	}
	todo, dirty, err := st.PendingMultipliers(ctx)
	if err != nil || len(todo) != 1 || todo[0].Code != "600000" || dirty {
		t.Fatalf("旧库待核: %v %v %v", todo, dirty, err)
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	from, to, err := st.MultiplierRange(ctx, "600000")
	if err != nil || from != "2024-01-02" || to != "2024-03-22" {
		t.Fatalf("范围 %s %s %v", from, to, err)
	}
	fresh := []ds.StockBar{
		{Date: "2024-01-02", Close: 8, Mult: 1},
		{Date: "2024-03-20", Close: 4, Mult: 2},
		{Date: "2024-03-21", Close: 5.01, Mult: 1.2},
		{Date: "2024-03-22", Close: 6, Mult: 1.3},
		{Date: "2024-03-25", Close: 7, Mult: 1.4},
		{Date: "2024-03-26", Close: 8, Mult: 1.5},
	}
	version := func() string {
		v, e := st.Setting(ctx, screenerHistoryKey)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	before := version()
	if n, _, err := st.ApplyMultipliers(ctx, todo[0], fresh); err != nil || n != 1 {
		t.Fatalf("写入 %d %v", n, err)
	}
	after := version()
	if after == before {
		t.Fatal("历史版本未变")
	}
	if n, _, err := st.ApplyMultipliers(ctx, todo[0], fresh); err != nil || n != 0 || version() != after {
		t.Fatalf("重复应用 %d %v", n, err)
	}
	bars, err := st.StockBars(ctx, "600000", "")
	if err != nil || len(bars) != 6 {
		t.Fatalf("日线: %v %v", bars, err)
	}
	for i, v := range []float64{1, 2, 1, 1, 1, 1.1} {
		if bars[i].Mult != v {
			t.Errorf("%d: %+v", i, bars[i])
		}
	}
	if bars[2].Close != 5 {
		t.Fatal("改了原收盘")
	}
	if pending, dirty, err := st.PendingMultipliers(ctx); err != nil || len(pending) != 0 || !dirty {
		t.Fatalf("重算标记: %v %v %v", pending, dirty, err)
	}
	if err := st.MultipliersRebuilt(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, dirty, err := st.PendingMultipliers(ctx); err != nil || len(pending) != 0 || dirty {
		t.Fatal("不应重复扫描")
	}
	if needed, err := st.NeedsMultiplierCheck(ctx); err != nil || needed {
		t.Fatalf("核对完成后不应再起空任务: %v", err)
	}
}

func TestTencentMultiplierStaleCheck(t *testing.T) {
	ctx := t.Context()
	st := openTemp(t)
	const code = "600000"
	bars := []ds.StockBar{{Date: "2024-01-02", Close: 10, Mult: 1}, {Date: time.Now().AddDate(0, 0, -1).Format(time.DateOnly), Close: 5, Mult: 1}}
	write := func() MultiplierCheck {
		t.Helper()
		if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{code: bars}); err != nil {
			t.Fatal(err)
		}
		todo, _, err := st.PendingMultipliers(ctx)
		if err != nil || len(todo) != 1 {
			t.Fatalf("待办: %v %v", todo, err)
		}
		return todo[0]
	}
	old := write()
	bars = append(bars, ds.StockBar{Date: time.Now().Format(time.DateOnly), Close: 6, Mult: 1})
	next := write()
	history := must(st.screenerHistoryVersion(ctx))(t)
	version := must(st.screenerDataVersion(ctx))(t)
	bars[1].Mult = 2
	if n, _, err := st.ApplyMultipliers(ctx, old, bars[:2]); err != nil || n != 0 {
		t.Fatalf("不能按过期核对结果写入: %d %v", n, err)
	}
	if must(st.screenerDataVersion(ctx))(t) != version {
		t.Error("过期任务不应改变版本")
	}
	if n, _, err := st.ApplyMultipliers(ctx, next, bars); err != nil || n != 1 {
		t.Fatalf("漏了新任务: %d %v", n, err)
	}
	if must(st.screenerDataVersion(ctx))(t) == version || must(st.screenerHistoryVersion(ctx))(t) != history {
		t.Error("只有近期乘数改变，应只推进最新版本")
	}
}

func TestTencentMultiplierGap(t *testing.T) {
	ctx := t.Context()
	st := openTemp(t)
	if _, _, err := st.PendingMultipliers(ctx); err != nil {
		t.Fatal(err)
	}
	bars := []ds.StockBar{{Date: "2024-01-02", Close: 10, Mult: 1}}
	if n, err := st.InsertMissingBars(ctx, "600000", "tencent", bars, nil); err != nil || n != 1 {
		t.Fatalf("补缺 %d %v", n, err)
	}
	if todo, _, err := st.PendingMultipliers(ctx); err != nil || len(todo) != 1 || todo[0].Code != "600000" {
		t.Fatalf("补缺写入的腾讯行没有登记: %v %v", todo, err)
	}
}

func TestStockSourceOnlyPreservesVersions(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	const code = "600000"
	bars := map[string][]ds.StockBar{code: {{Date: "2020-01-02", Close: 10, Mult: 1}, {Date: time.Now().Format(time.DateOnly), Close: 11, Mult: 1}}}
	if err := s.SaveStockBars(ctx, "tencent", bars); err != nil {
		t.Fatal(err)
	}
	v := must(s.MultiFactorDataVersion(ctx))(t)
	for _, source := range []string{"tdx", "tencent"} {
		if err := s.SaveStockBars(ctx, source, bars); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.duckRead.QueryRowContext(ctx, "SELECT COUNT(*) FROM stock_bar WHERE code=? AND source=?", code, source).Scan(&n); err != nil || n != 2 {
			t.Fatal("来源未更新", n, err)
		}
		if got := must(s.MultiFactorDataVersion(ctx))(t); got != v {
			t.Errorf("只换来源不应刷新 %s -> %s", v, got)
		}
	}
}

func TestMultiplierCheckOnlyRegistersCorrections(t *testing.T) {
	ctx, s := t.Context(), openTemp(t)
	const code = "600000"
	bars := []ds.StockBar{{Date: "2024-01-02", Close: 8, Mult: 1}, {Date: "2024-01-03", Close: 4, Mult: 1}}
	if err := s.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{code: bars}); err != nil {
		t.Fatal(err)
	}
	todo, _, err := s.PendingMultipliers(ctx)
	if err != nil || len(todo) != 1 {
		t.Fatalf("待核对：%v %v", todo, err)
	}
	before := must(s.ScreenerBacktestVersion(ctx))(t)
	// 登记一旦写入，选股就拿不到版本。让登记失败，区分从未登记和先登记再清掉。
	if _, err := s.db.Exec(`CREATE TRIGGER reject_registration BEFORE INSERT ON meta
 WHEN new.key GLOB 'screener.pending.*' BEGIN SELECT RAISE(ABORT,'registration'); END`); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.ApplyMultipliers(ctx, todo[0], bars); err != nil || n != 0 {
		t.Fatalf("无更正时不应登记：%d %v", n, err)
	}
	if todo, _, err := s.PendingMultipliers(ctx); err != nil || len(todo) != 0 {
		t.Fatalf("核对后仍有待办：%v %v", todo, err)
	}
	if got := must(s.ScreenerBacktestVersion(ctx))(t); got != before {
		t.Fatal("无更正时不应改变版本")
	}

	// 真正的更正必须先登记再提交。登记失败时，行情和待办一起回滚，重试仍可修正。
	if _, err := s.duck.Exec("INSERT INTO market_meta(key,value) VALUES (?,?)", multPending+code, todo[0].stamp); err != nil {
		t.Fatal(err)
	}
	bars[1].Mult = 2
	if _, _, err := s.ApplyMultipliers(ctx, todo[0], bars); err == nil {
		t.Fatal("登记失败，不能提交更正")
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_registration"); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.ApplyMultipliers(ctx, todo[0], bars); err != nil || n != 1 {
		t.Fatalf("更正重试：%d %v", n, err)
	}
	if got := must(s.ScreenerBacktestVersion(ctx))(t); got == before {
		t.Fatal("更正后必须推进版本")
	}
}
