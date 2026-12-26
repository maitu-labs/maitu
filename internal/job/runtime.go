package job

import (
	"context"
	"slices"
	"time"

	ds "market-thermometer/internal/datasource"
)

type runtimeCfg struct {
	hub       *ds.Hub
	start     time.Time
	stocks    []ds.StockSource
	stockConc int
	funds     []ds.StockSource
	skipFunds bool
	fundNAV   []ds.FundSource
}

type runtimeKey struct{ runner *Runner }

func (r *Runner) runtime(ctx context.Context) *runtimeCfg {
	if cfg, ok := ctx.Value(runtimeKey{r}).(*runtimeCfg); ok {
		return cfg
	}
	return r.runtimeCfg.Load()
}

func (r *Runner) withRuntime(ctx context.Context) context.Context {
	key := runtimeKey{r}
	if ctx.Value(key) != nil {
		return ctx
	}
	return context.WithValue(ctx, key, r.runtimeCfg.Load())
}

// ConfigureRuntime 发布一次完整的运行时配置，已经开始的任务继续使用其快照。
func (r *Runner) ConfigureRuntime(hub *ds.Hub, start time.Time, stocks, funds []ds.StockSource, concurrency int, skipFunds bool, fundNAV []ds.FundSource) {
	r.runtimeCfg.Store(&runtimeCfg{
		hub: hub.Snapshot(), start: start, stocks: slices.Clone(stocks), stockConc: max(1, concurrency),
		funds: slices.Clone(funds), skipFunds: skipFunds, fundNAV: slices.Clone(fundNAV),
	})
}

func (r *Runner) updateRuntime(update func(*runtimeCfg)) {
	for {
		previous := r.runtimeCfg.Load()
		next := *previous
		update(&next)
		if r.runtimeCfg.CompareAndSwap(previous, &next) {
			return
		}
	}
}

// SetStocks 更新个股数据源优先级和并发数。
func (r *Runner) SetStocks(sources []ds.StockSource, concurrency int) {
	r.updateRuntime(func(cfg *runtimeCfg) { cfg.stocks, cfg.stockConc = slices.Clone(sources), max(1, concurrency) })
}

func (r *Runner) SetFundSources(sources []ds.StockSource) {
	r.updateRuntime(func(cfg *runtimeCfg) { cfg.funds = slices.Clone(sources) })
}

func (r *Runner) SetSkipFunds(skip bool) {
	r.updateRuntime(func(cfg *runtimeCfg) { cfg.skipFunds = skip })
}

func (r *Runner) SetFundNAVSources(sources []ds.FundSource) {
	r.updateRuntime(func(cfg *runtimeCfg) { cfg.fundNAV = slices.Clone(sources) })
}

func (r *Runner) SetBackfillStart(start time.Time) {
	r.updateRuntime(func(cfg *runtimeCfg) { cfg.start = start })
}

func (cfg *runtimeCfg) chain(kind string) []ds.StockSource {
	if kind == ds.KindFund && len(cfg.funds) > 0 {
		return cfg.funds
	}
	return cfg.stocks
}

// canFetchBars 表示有没有数据源可能给出这只证券的日线。内置源都没有北交所的历史日线，
// 只配了内置源时不必去问；装了外部个股插件才值得试。
func (cfg *runtimeCfg) canFetchBars(code, kind string) bool {
	srcs := cfg.chain(kind)
	if !ds.IsBeijingShare(code) {
		return len(srcs) > 0
	}
	return slices.ContainsFunc(srcs, func(s ds.StockSource) bool { return !ds.BuiltinStock(s.Name()) })
}

func (cfg *runtimeCfg) hasStocks() bool { return len(cfg.stocks) > 0 || len(cfg.funds) > 0 }
