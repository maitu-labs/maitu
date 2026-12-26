package job

import (
	"context"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// SimAttribution 只读回放，切换复盘区间不写回挂单。区间前的持仓、成本和除权仍从开户日开始算。
func SimAttribution(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, from string, now time.Time) (sim.State, float64, error) {
	acc, err := st.SimAccount(ctx, id)
	if err != nil {
		return sim.State{}, 0, err
	}
	orders, err := st.SimOrders(ctx, id)
	if err != nil {
		return sim.State{}, 0, err
	}
	in, _, _, _, err := simInputs(ctx, st, hub, mkt, acc, orders, nil, now)
	if err != nil {
		return sim.State{}, 0, err
	}
	in.AttributionFrom = from
	_, state := sim.Replay(in)
	return state, acc.Cash, nil
}
