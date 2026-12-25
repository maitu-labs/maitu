package job

import (
	"context"
	"fmt"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy"
)

// ScoreResult 是一次重算的摘要。
type ScoreResult struct {
	Version string
	Days    int
	Last    engine.Day
	Sources map[market.Role]string
	Events  int
	State   engine.State

	// 供收盘后记录信号战绩（RecordScoreSignals）使用。
	params    engine.Params
	days      []engine.Day
	allEvents []engine.Event
}

// LoadDays 读取该市场各角色的原始数据，按参数 p 计算全部交易日得分（只读，不写库）。
// LoadDaysHistory 给回测、模型体检这类要用温度历史的地方用：参数启用了市场广度（第三维权重大于 0）、
// 而长历史还没就绪时返回 ErrHistoryPending。这时广度一天都没有，温度只按三维算；拿它回测出来的年化、
// 择时事件看上去正常，等广度补上、整段重算之后就变了。当天的打分和仓位建议不走这里（仍按三维算并注明）。
func LoadDaysHistory(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p engine.Params) ([]engine.Day, map[market.Role]string, error) {
	if err := BreadthHistoryPending(ctx, st, p); err != nil {
		return nil, nil, err
	}
	return LoadDays(ctx, st, hub, mkt, p)
}

// BreadthHistoryPending：参数用到市场广度、长历史又没就绪时返回 ErrHistoryPending。
func BreadthHistoryPending(ctx context.Context, st *store.Store, p engine.Params) error {
	if st == nil || p.Weights[2] <= 0 {
		return nil
	}
	if err := st.RequireLongHistory(ctx); IsHistoryPending(err) {
		return err
	}
	return nil
}

func LoadDays(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p engine.Params) ([]engine.Day, map[market.Role]string, error) {
	inputs, sources, err := LoadInputs(ctx, st, hub, mkt, p)
	if err != nil {
		return nil, sources, err
	}
	strat, err := strategy.Get(strategy.Default)
	if err != nil {
		return nil, sources, err
	}
	return strat.Run(inputs, p).Days, sources, nil
}

// LoadInputs 读取并合并市场原始序列，只做本地读和对齐，供多组参数复用同一份输入。
func LoadInputs(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p engine.Params) (engine.Inputs, map[market.Role]string, error) {
	cov, err := st.Coverage(ctx)
	if err != nil {
		return engine.Inputs{}, nil, err
	}
	sources := map[market.Role]string{}
	raw := map[market.Role][]ds.Point{}
	hub = hub.Snapshot()
	for role, metric := range mkt.Roles {
		var route []string
		if hub != nil {
			route = hub.Route(metric)
		}
		pts, src, err := loadMetricSeries(ctx, st, metric, route, cov)
		if err != nil {
			return engine.Inputs{}, nil, err
		}
		if len(pts) == 0 {
			if role == market.RoleClose {
				return engine.Inputs{}, nil, fmt.Errorf("尚未同步核心指数历史收盘价，请先在「数据同步」页执行同步")
			}
			continue
		}
		raw[role] = pts
		sources[role] = src
	}
	// 缺广度（全市场个股日线未回填）不在这里改权重：这里改的只是参数副本，打分仍会把广度当作已启用、每天降级。
	// 缺失维度只影响它自己的口径在 engine.Compute 里统一处理（整段没有数据的维度等同于未启用）。
	inputs := engine.Align(raw, p.MaxFillDays)
	if mkt.Roles[market.RolePE] == ds.CNHS300PE {
		fallback, err := readHS300PEFallback(ctx, st, inputs.Dates)
		if err != nil {
			return engine.Inputs{}, nil, err
		}
		applyHS300PE(&inputs, raw[market.RolePE], fallback)
	}
	return inputs, sources, nil
}

// Run 读取该市场各角色的原始数据，用当前策略插件计算得分、状态与事件（只读，不写库）。
func Run(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, p engine.Params) (strategy.Result, map[market.Role]string, error) {
	strat, err := strategy.Get(strategy.Default)
	if err != nil {
		return strategy.Result{}, nil, err
	}
	inputs, sources, err := LoadInputs(ctx, st, hub, mkt, p)
	if err != nil {
		return strategy.Result{}, nil, err
	}
	return strat.Run(inputs, p), sources, nil
}

// loadMetricSeries 合并已落盘的全部来源，并返回最高优先级的实际来源。
func loadMetricSeries(ctx context.Context, st *store.Store, metric ds.MetricID, route []string, cov []store.Coverage) ([]ds.Point, string, error) {
	return LoadMetricRange(ctx, st, metric, route, cov, "", "")
}

// LoadMetricRange 合并各来源的本地日线，按配置的路由优先级取值。
func LoadMetricRange(ctx context.Context, st *store.Store, metric ds.MetricID, route []string, cov []store.Coverage, from, to string) ([]ds.Point, string, error) {
	return store.LoadMetricRange(ctx, st, metric, route, cov, from, to)
}

// MetricSourceOrder 返回参与历史序列合并的来源，首项优先级最高。
func MetricSourceOrder(metric ds.MetricID, route []string, cov []store.Coverage, from, to string) []string {
	return store.MetricSourceOrder(metric, route, cov, from, to)
}

var scoreMu sync.Mutex

// Score 按生效参数重算该市场全部得分、状态机与事件并写库（全量重算，幂等）。
func Score(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, now time.Time) (*ScoreResult, error) {
	scoreMu.Lock()
	defer scoreMu.Unlock()
	p, err := st.ActiveParams(ctx, now)
	if err != nil {
		return nil, err
	}
	out, sources, err := Run(ctx, st, hub, mkt, p)
	if err != nil {
		return nil, err
	}
	days, states, events := out.Days, out.States, out.Events
	res := &ScoreResult{Version: p.Version(), Sources: sources, params: p, days: days, allEvents: events}
	if err := st.ReplaceScoreBundle(ctx, mkt.ID, res.Version, days, states, events); err != nil {
		return nil, err
	}
	res.Days, res.Events = len(days), len(events)
	if n := len(days); n > 0 {
		res.Last, res.State = days[n-1], states[n-1]
	}
	return res, nil
}
