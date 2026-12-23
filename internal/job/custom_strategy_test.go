package job

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCustomBacktestSendsIndexHighAndLowToPlugin(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "strategy.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	points := []ds.Point{{Date: "2026-11-27", Value: 4000}, {Date: "2026-11-30", Value: 4100}}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", points, now); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	manifest := `{"name":"index_bar_fixture","kind":"strategy","version":"1.0.0"}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := ext.Install(ext.Spec{
		Dir: dir, Command: []string{os.Args[0], "-test.run=^TestIndexBarPluginProcess$"},
		Env: []string{"MT_INDEX_BAR_TEST=1"}, Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ext.Uninstall(p.Manifest().ID())
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	result, err := r.RunCustomBacktest(ctx, backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "index", Code: "000300"}, Plugin: p.Manifest().Name,
	}, false)
	if err != nil || len(result.Position) != len(points) {
		t.Fatalf("external index strategy: positions %v, error %v", result.Position, err)
	}
}

func TestIndexBarPluginProcess(t *testing.T) {
	if os.Getenv("MT_INDEX_BAR_TEST") != "1" {
		t.Skip("plugin fixture process")
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req struct {
			ID     int64
			Method string
			Params struct{ Bars []ext.StrategyBar }
		}
		if in.Decode(&req) != nil {
			os.Exit(1)
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": struct{}{}}
		if req.Method == "strategy.run" {
			positions := make([]backtest.TargetPosition, 0, len(req.Params.Bars))
			for _, bar := range req.Params.Bars {
				if bar.Close <= 0 || bar.High != bar.Close || bar.Low != bar.Close {
					delete(resp, "result")
					resp["error"] = map[string]any{"code": -32000, "message": "index bar high and low must equal close", "data": bar}
					break
				}
				positions = append(positions, backtest.TargetPosition{Date: bar.Date})
			}
			if resp["error"] == nil {
				resp["result"] = map[string]any{"positions": positions}
			}
		}
		if out.Encode(resp) != nil {
			os.Exit(1)
		}
		if req.Method == "shutdown" {
			os.Exit(0)
		}
	}
}

func TestPlanFromStrategyRejectsUnmappedIndex(t *testing.T) {
	r := &Runner{}
	_, _, err := r.PlanFromStrategy(t.Context(), 1, backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "index", Code: "399006"},
	}, StrategyRef{AllocPct: DefaultStrategyAllocPct}, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "399006") || !strings.Contains(err.Error(), "场内 ETF") {
		t.Fatalf("expected actionable unmapped index error, got %v", err)
	}
}

// P9-A2：个股自定义策略的滚动股息率需按送转折算到当前股本口径。
func TestCustomBacktestDividendYieldAdjustsBonusShares(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "strategy.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600012", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var bars []ds.StockBar
	for i := 0; i < 366; i++ {
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		bar := ds.StockBar{Date: date, Close: 11, Mult: 1}
		switch {
		case date >= "2024-07-01":
			bar.Close = 5
		case date >= "2024-06-03":
			bar.Close = 10
		}
		if date == "2024-06-03" {
			bar.Mult = 1.1 // 每股派 1 元
		}
		if date == "2024-07-01" {
			bar.Mult = 2 // 10 送 10
		}
		bars = append(bars, bar)
	}
	if err := st.SaveStockBars(ctx, "mock", map[string][]ds.StockBar{"600012": bars}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600012", ExDate: "2024-06-03", ReportDate: "2023-12-31", CashPerShare: 1}}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, &ds.Hub{}, market.CN, time.Date(2025, 1, 10, 18, 0, 0, 0, ds.Shanghai))
	pts, _, err := r.customBacktestPoints(ctx, backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "stock", Code: "600012"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, p := range pts {
		if p.DivYieldTTM != nil {
			got[p.Date] = *p.DivYieldTTM
		}
	}
	if v := got["2024-06-30"]; v != 10 {
		t.Fatalf("送转前股息率应为 10%%（1/10），实际 %v", v)
	}
	if v := got["2024-12-31"]; v != 10 {
		t.Fatalf("10 送 10 后股息率应为 10%%（0.5/5），实际 %v", v)
	}
}
