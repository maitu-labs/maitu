package job

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/strategy/registry"
)

// multiFactorFixture：6 只股票 90 个交易日的合成行情，A 动量最强；Z 第 60 个交易日后退市。
func multiFactorFixture(t *testing.T) (*Runner, []string, time.Time) {
	t.Helper()
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mf.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var days []string
	for d := time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC); len(days) < 90; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append(days, d.Format(time.DateOnly))
		}
	}
	var bench []ds.Point
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", bench, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", bench, time.Now()); err != nil {
		t.Fatal(err)
	}
	growth := map[string]float64{"600001": 0.004, "600002": 0.003, "600003": 0.002, "600004": 0.001, "600005": -0.001, "600009": 0.005}
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for code, g := range growth {
		last := len(days)
		if code == "600009" {
			last = 60
		}
		for i, d := range days[:last] {
			pe := 10 + float64(i%7)
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: 10 * math.Pow(1+g, float64(i)), Mult: 1})
			ext[code] = append(ext[code], ds.StockExt{Date: d, Amount: 5e7, PETTM: &pe})
		}
		if err := st.UpsertStockList(ctx, []ds.Stock{{Code: code, Kind: ds.KindStock, Delisted: code == "600009"}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	now, _ := time.ParseInLocation("2006-01-02 15:04", days[len(days)-1]+" 20:00", ds.Shanghai)
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	return r, days, now
}

func TestMultiFactorCrossSectionIsPointInTime(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	ctx := t.Context()
	decision := days[70]
	roeBefore, roeOnDay := 30.0, 99.0
	if err := r.store.SaveFundamentals(ctx, []ds.Fundamental{
		{Code: "600001", ReportDate: "2025-06-30", Published: days[60], ROE: &roeBefore},
		{Code: "600001", ReportDate: "2025-09-30", Published: decision, ROE: &roeOnDay}, // 决策日当天发布：不可用
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 600007 的扩展数据止于决策日前一天（常见于扩展数据晚一天入库）：PE 取前一交易日；决策日之后的 PE 不可用
	prev, future := 21.0, 999.0
	var lateBars []ds.StockBar
	for _, d := range days {
		lateBars = append(lateBars, ds.StockBar{Date: d, Close: 10, Mult: 1})
	}
	if err := r.store.UpsertStockList(ctx, []ds.Stock{{Code: "600007", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600007": lateBars}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveStockExt(ctx, map[string][]ds.StockExt{"600007": {{Date: days[69], Amount: 5e7, PETTM: &prev}, {Date: days[71], Amount: 5e7, PETTM: &future}}}); err != nil {
		t.Fatal(err)
	}
	cross, err := r.store.MultiFactorSource(days[0], decision).CrossSection(ctx, decision)
	if err != nil {
		t.Fatal(err)
	}
	var a *backtest.MFStock
	for i := range cross {
		if cross[i].Code == "600001" {
			a = &cross[i]
		}
	}
	if a == nil || !a.Traded || a.ROE == nil || *a.ROE != roeBefore {
		t.Fatalf("fundamentals must be published strictly before the decision day: %+v", a)
	}
	wantRet20 := math.Pow(1.004, 20) - 1
	if a.Ret20 == nil || math.Abs(*a.Ret20-wantRet20) > 1e-9 || a.Ret60 == nil || math.Abs(*a.Ret60-(math.Pow(1.004, 60)-1)) > 1e-9 {
		t.Fatalf("momentum must use bars up to the decision day only: ret20=%v ret60=%v", a.Ret20, a.Ret60)
	}
	if math.Abs(a.Close-10*math.Pow(1.004, 70)) > 1e-9 || a.AvgAmount != 5e7 || a.PE == nil {
		t.Fatalf("close/amount/pe: %+v", a)
	}
	for _, c := range cross {
		if c.Code == "600007" && (c.PE == nil || *c.PE != prev) {
			t.Fatalf("PE should fall back to the previous day, never the future: %v", deref(c.PE))
		}
	}
	delisted, err := r.store.MultiFactorSource(days[0], decision).Delistings(ctx)
	if err != nil || delisted["600009"] != days[59] {
		t.Fatalf("delistings %v %v", delisted, err)
	}
}

func TestMultiFactorBacktestAndSimProposalGoThroughRisk(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, CostBps: 10, StampDutyBps: 5}
	res, err := r.RunMultiFactorBacktest(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rebalances) < 3 || len(res.Equity) != len(days) || res.Summary.TotalCost <= 0 {
		t.Fatalf("backtest: rebalances=%d days=%d cost=%v", len(res.Rebalances), len(res.Equity), res.Summary.TotalCost)
	}
	// 首日截面没有动量数据（全部中性分），按代码排序；之后应选出动量最强、未退市的股票
	last := res.Rebalances[len(res.Rebalances)-1]
	if last.Picks[0].Code != "600001" || strings.Contains(last.Picks[0].Code, "600009") {
		t.Fatalf("last picks %+v", last.Picks)
	}
	if res.Summary.Liquidations != 1 || res.Liquidations[0].Code != "600009" || res.Liquidations[0].LastDate != days[59] {
		t.Fatalf("liquidation %+v", res.Liquidations)
	}

	completeMFDay(t, r, days[len(days)-1])
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Name: "mf", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.PlanMultiFactor(ctx, account, spec, StrategyRef{Key: MultiFactorKey(1), AllocPct: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Date != days[len(days)-1] || len(p.Plan.Orders) != 3 || p.Plan.Orders[0].Side != sim.Buy {
		t.Fatalf("proposal: %+v", p)
	}
	token := p.Plan.Confirmation(account, p.Date)
	if _, _, err := r.ConfirmMultiFactor(ctx, account, spec, StrategyRef{Key: MultiFactorKey(1), AllocPct: 1}, "stale", now); !errors.Is(err, store.ErrSimProposalChanged) {
		t.Fatalf("stale token: %v", err)
	}
	// 熔断期间确认提案被核心风控拦截，并写审计
	if err := r.store.SaveSimRiskRules(ctx, sim.RiskRules{Halted: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ConfirmMultiFactor(ctx, account, spec, StrategyRef{Key: MultiFactorKey(1), AllocPct: 1}, token, now); !errors.Is(err, ErrSimRiskRejected) {
		t.Fatalf("halt must reject proposal orders: %v", err)
	}
	if audits, _ := r.store.RecentAudits(ctx, "sim.risk.reject", 5); len(audits) != 1 {
		t.Fatalf("risk rejection not audited: %v", audits)
	}
	if err := r.store.SaveSimRiskRules(ctx, sim.RiskRules{MaxPositionPct: 50}); err != nil {
		t.Fatal(err)
	}
	ids, date, err := r.ConfirmMultiFactor(ctx, account, spec, StrategyRef{Key: MultiFactorKey(1), AllocPct: 1}, token, now)
	if err != nil || len(ids) != 3 || date != p.Date {
		t.Fatalf("confirm: %v %v %v", ids, date, err)
	}
	orders, _ := r.store.SimOrders(ctx, account)
	for _, o := range orders {
		if o.Source != "strategy" || o.Status != sim.StatusPending {
			t.Fatalf("order %+v", o)
		}
	}
}

// 选股条件同时作用于回测与模拟盘调仓提案（同一入口 backtest.MultiFactorCross），保存的方案回测与下单用同一股票池。
func TestMultiFactorScreenAppliesToBacktestAndSimProposal(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	// 前 20 日涨幅 ≤ 7%：剔除动量最强的 600001（约 8.3%），保留 600002–600005
	spec := backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, CostBps: 10, StampDutyBps: 5,
		Screen: &screen.Filter{Ret20Max: new(7.0)}}
	res, err := r.RunMultiFactorBacktest(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if first := res.Rebalances[0]; first.Universe != 0 || first.Picks == nil || len(first.Picks) != 0 {
		t.Fatalf("首日没有 20 日涨幅数据，按选股器口径不通过条件：%+v", first)
	}
	for _, reb := range res.Rebalances {
		for _, p := range reb.Picks {
			if p.Code == "600001" {
				t.Fatalf("%s 选入了不满足条件的 600001", reb.Decision)
			}
		}
	}
	last := res.Rebalances[len(res.Rebalances)-1]
	if len(last.Picks) != 3 || last.Picks[0].Code != "600002" {
		t.Fatalf("last picks %+v", last.Picks)
	}
	completeMFDay(t, r, days[len(days)-1])
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Name: "mf-screen", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.PlanMultiFactor(ctx, account, spec, StrategyRef{Key: MultiFactorKey(1), AllocPct: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Picks) != 3 || p.Universe != 4 {
		t.Fatalf("proposal picks=%+v universe=%d", p.Picks, p.Universe)
	}
	for _, pick := range p.Picks {
		if pick.Code == "600001" {
			t.Fatalf("proposal must apply the same screen: %+v", p.Picks)
		}
	}
}

// 指数当天的点位已到、个股只到了几只：回测算到上一交易日；要下单的预览直接说明，不按这几只换仓。
func TestMultiFactorWaitsForFullMarketDay(t *testing.T) {
	r, days, now := multiFactorFixture(t) // 夹具里 5 只在市股票有当天日线
	ctx := t.Context()
	today, prev := days[len(days)-1], days[len(days)-2]
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	for i := range HealthStockUniverseMin {
		code := fmt.Sprintf("00%04d", i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		bars[code] = []ds.StockBar{{Date: prev, Close: 10, Mult: 1}}
	}
	if err := r.store.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	spec := backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, CostBps: 10, StampDutyBps: 5}
	end := func(want string) {
		t.Helper()
		res, err := r.RunMultiFactorBacktest(ctx, spec)
		if err != nil || res.Dates[len(res.Dates)-1] != want {
			t.Fatalf("回测截止日应为 %s：%v %v", want, res.Dates, err)
		}
	}
	end(prev)
	if _, _, _, err := r.mfTarget(ctx, spec, now); err == nil || !strings.Contains(err.Error(), today+" 的全市场日线还没同步完（完整的到 "+prev+"）") {
		t.Fatalf("当天日线不全时不给调仓目标：%v", err)
	}
	gap := func() string {
		t.Helper()
		g, err := r.followGap(ctx, StrategyDef{Kind: registry.KindMultiFactor, MF: &spec}, today)
		if err != nil {
			t.Fatal(err)
		}
		return g.Text
	}
	if gap() == "" {
		t.Fatal("自动跟踪应先等补齐")
	}
	for code := range bars {
		bars[code] = []ds.StockBar{{Date: today, Close: 10, Mult: 1}}
	}
	if err := r.store.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	end(today)
	if target, _, _, err := r.mfTarget(ctx, spec, now); err != nil || target.Date != today {
		t.Fatalf("同步做完后照常：%+v %v", target, err)
	}
	if g := gap(); g != "" {
		t.Fatalf("同步做完后不再等：%s", g)
	}
}

func TestMultiFactorRealTotalReturnOnly(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: days[0], To: days[2], Weights: map[string]float64{"momentum": 100}}
	prices := []ds.Point{{Date: days[0], Value: 100}, {Date: days[2], Value: 110}}
	if err := r.store.ReplacePoints(ctx, ds.CNHS300TRClose, "csindex", prices, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.UpsertPoints(ctx, ds.CNHS300TRClose, ds.HS300TREstimatedSource, []ds.Point{{Date: days[1], Value: 105}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunMultiFactorBacktest(ctx, spec); err == nil || !strings.Contains(err.Error(), days[1]) {
		t.Fatalf("不应拿估计值或跳过缺失交易日 %v", err)
	}
	if _, err := r.store.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: days[1], Value: 104}}, now); err != nil {
		t.Fatal(err)
	}
	if res, err := r.RunMultiFactorBacktest(ctx, spec); err != nil || res.Bench[1] != 1.04 || res.Bench[2] != 1.1 {
		t.Fatalf("应使用全收益 %v %v", res.Bench, err)
	}
}
