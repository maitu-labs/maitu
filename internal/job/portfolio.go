package job

import (
	"context"
	"fmt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

// AnalyzePortfolio 读取本地数据分析组合：股票、场内基金用后复权价（由不复权收盘价与除权乘数链式计算），
// 场外基金用累计净值；沪深300 价格指数只提供交易日历，对照用中证全收益实值。
func AnalyzePortfolio(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p store.Portfolio, start string, rebalance string, dca, costBps float64) (portfolio.Output, error) {
	in, err := portfolioInput(ctx, st, hub, mkt, p)
	if err != nil {
		return portfolio.Output{}, err
	}
	in.Start, in.Rebalance, in.DCA, in.CostBps = start, rebalance, dca, costBps
	return portfolio.Analyze(in), nil
}

func AnalyzeAdvancedPortfolio(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p store.Portfolio, cap float64) (portfolio.AdvancedOutput, error) {
	in, err := portfolioInput(ctx, st, hub, mkt, p)
	if err != nil {
		return portfolio.AdvancedOutput{}, err
	}
	in.Start = p.Start
	return portfolio.AnalyzeAdvanced(in, cap)
}

func portfolioInput(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p store.Portfolio) (portfolio.Input, error) {
	calendar, err := loadMetric(ctx, st, hub, mkt.Roles[market.RoleClose])
	if err != nil {
		return portfolio.Input{}, err
	}
	in := portfolio.Input{Bench: map[string]float64{}}
	for _, pt := range calendar {
		in.Calendar = append(in.Calendar, pt.Date)
	}
	// 不走来源合并，避免用估算序列或价格指数填补全收益缺口。
	bench, err := st.Series(ctx, ds.CNHS300TRClose, "csindex", "", "")
	if err != nil {
		return portfolio.Input{}, err
	}
	for _, pt := range bench {
		in.Bench[pt.Date] = pt.Value
	}
	for _, it := range p.Items {
		a := portfolio.Asset{Key: it.Kind + ":" + it.Code, Label: it.Name, Weight: it.Weight, Prices: map[string]float64{}}
		if a.Label == "" {
			a.Label = it.Code
		}
		switch it.Kind {
		case store.SecStock, store.SecFund:
			bars, err := st.StockBars(ctx, it.Code, "")
			if err != nil {
				return portfolio.Input{}, err
			}
			dates, closes, mults := make([]string, len(bars)), make([]float64, len(bars)), make([]float64, len(bars))
			for i, b := range bars {
				dates[i], closes[i], mults[i] = b.Date, b.Close, b.Mult
			}
			a.Prices = portfolio.HFQ(dates, closes, mults)
			exts, err := st.StockExt(ctx, it.Code)
			if err != nil {
				return portfolio.Input{}, err
			}
			a.Blocked = map[string]bool{}
			for _, e := range exts {
				if e.VolumeKnown() && e.Volume <= 0 {
					a.Blocked[e.Date] = true
				}
			}
		case store.SecOFund:
			navs, err := st.FundNAV(ctx, it.Code)
			if err != nil {
				return portfolio.Input{}, err
			}
			for _, n := range navs {
				if n.AccNAV > 0 {
					a.Prices[n.Date] = n.AccNAV
				}
			}
		default:
			return portfolio.Input{}, fmt.Errorf("未知的证券类别 %q", it.Kind)
		}
		in.Assets = append(in.Assets, a)
	}
	return in, nil
}

// loadMetric 读取按来源优先级合并的整段序列。
func loadMetric(ctx context.Context, st *store.Store, hub *ds.Hub, metric ds.MetricID) ([]ds.Point, error) {
	cov, err := st.Coverage(ctx)
	if err != nil {
		return nil, err
	}
	pts, _, err := loadMetricSeries(ctx, st, metric, hub.Route(metric), cov)
	if err != nil {
		return nil, err
	}
	if len(pts) == 0 {
		return nil, fmt.Errorf("%w：本地没有 %s 的数据，先同步指标", ErrNeedSync, metric)
	}
	return pts, nil
}
