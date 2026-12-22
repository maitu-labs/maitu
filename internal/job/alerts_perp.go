package job

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

// 永续指标复合告警（P9-C3）：funding_annual / oi_growth_24h / basis_pct / perp_signal。
// 周期评估（默认每 5 分钟），只读本地 DuckDB 永续数据（复用 LoadCryptoDerivatives），不发网络请求；
// 永续未启用、交易对未配置或数据过期时条件按不满足处理（降级说明见 store.PerpEvaluationNote）。
// 触发去重复用 ObserveComposite 的冷却与静默时段，推送复用告警投递通道。

const (
	defaultPerpEvalEvery = 5 * time.Minute
	perpFundingMaxAge    = 12 * time.Hour // 资金费率最长 8 小时结算一次
	perpBarMaxAge        = 3 * time.Hour  // 1h 基差与持仓量
	perpLookbackDays     = 3
)

// SetPerpConfig 注入永续配置读取函数（热更新后读取最新配置）。
func (e *AlertEngine) SetPerpConfig(get func() config.CryptoPerp) {
	e.perpMu.Lock()
	e.perpConfig = get
	e.perpMu.Unlock()
}

func (e *AlertEngine) currentPerpConfig() (config.CryptoPerp, bool) {
	e.perpMu.Lock()
	get := e.perpConfig
	e.perpMu.Unlock()
	if get == nil {
		return config.CryptoPerp{}, false
	}
	p := get()
	return p, p.Enabled && len(p.Venues) > 0 && len(p.Symbols) > 0
}

func (e *AlertEngine) runPerpLoop(ctx context.Context) {
	every := e.perpEvery
	if every <= 0 {
		every = defaultPerpEvalEvery
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						log.Printf("永续指标告警评估 panic: %v", recovered)
					}
				}()
				evalCtx, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				if err := e.EvaluatePerp(evalCtx); err != nil && ctx.Err() == nil {
					log.Printf("永续指标告警评估: %v", err)
				}
			}()
		}
	}
}

// PerpMetrics 是一个交易所 / 交易对的最新永续指标（百分比口径；nil 表示数据缺失或过期）。
type PerpMetrics struct {
	FundingAnnual *float64
	OIGrowth24h   *float64
	BasisPct      *float64
	Signal        *float64
}

// ComputePerpMetrics 从本地永续数据计算告警所需的最新指标。
func ComputePerpMetrics(ctx context.Context, st *store.Store, venue, symbol, oiPeriod string, now time.Time) (PerpMetrics, error) {
	d, err := LoadCryptoDerivatives(ctx, st, venue, symbol, oiPeriod, perpLookbackDays, now)
	if err != nil {
		return PerpMetrics{}, err
	}
	var out PerpMetrics
	nowMS := now.UnixMilli()
	fresh := func(t int64, age time.Duration) bool { return t > 0 && nowMS-t <= age.Milliseconds() }
	fundingFresh := false
	if n := len(d.Funding); n > 0 && fresh(d.Funding[n-1].T, perpFundingMaxAge) {
		fundingFresh = true
		if a := d.Funding[n-1].Annualized; a != nil {
			out.FundingAnnual = new(*a * 100)
		}
	}
	periodMS := perpOIPeriodMS[oiPeriod]
	if periodMS <= 0 {
		periodMS = time.Hour.Milliseconds()
	}
	if n := len(d.OI); n > 0 && fresh(d.OI[n-1].T, max(perpBarMaxAge, 3*time.Duration(periodMS)*time.Millisecond)) {
		latest := d.OI[n-1]
		ts := make([]int64, n)
		for i := range d.OI {
			ts[i] = d.OI[i].T
		}
		if idx := nearestIndex(ts, latest.T-24*time.Hour.Milliseconds(), periodMS); idx >= 0 && d.OI[idx].OIUSD > 0 {
			out.OIGrowth24h = new((latest.OIUSD/d.OI[idx].OIUSD - 1) * 100)
		}
	}
	if n := len(d.Basis); n > 0 && fresh(d.Basis[n-1].T, perpBarMaxAge) {
		out.BasisPct = new(d.Basis[n-1].BasisPct * 100)
	}
	if fundingFresh {
		signal := 0.0
		for _, s := range d.Signals {
			if s.Status != signalTriggered {
				continue
			}
			switch s.Kind {
			case "overheat":
				// 共振信号内部取回看窗口内「最新」的持仓与基差，不检查是否过期；
				// 过热要求这两项本身也新鲜（上面已按新鲜度计算），否则不认。冰点只依赖资金费率。
				if out.OIGrowth24h != nil && out.BasisPct != nil {
					signal = 1
				}
			case "freeze":
				signal = -1
			}
		}
		out.Signal = &signal
	}
	return out, nil
}

func (m PerpMetrics) value(metric string) *float64 {
	switch metric {
	case "funding_annual":
		return m.FundingAnnual
	case "oi_growth_24h":
		return m.OIGrowth24h
	case "basis_pct":
		return m.BasisPct
	case "perp_signal":
		return m.Signal
	}
	return nil
}

// EvaluatePerp 评估全部启用的永续指标复合告警。
func (e *AlertEngine) EvaluatePerp(ctx context.Context) error {
	cfg, ok := e.currentPerpConfig()
	if !ok {
		return nil
	}
	alerts, err := e.store.CompositeAlerts(ctx)
	if err != nil {
		return err
	}
	now := e.now()
	cache := map[[2]string]PerpMetrics{}
	var failures []error
	for _, alert := range alerts {
		if !alert.Enabled || !alert.HasPerpMetric() {
			continue
		}
		values := make([]bool, 0, len(alert.Conditions))
		for _, c := range alert.Conditions {
			venue := c.Venue
			if venue == "" {
				venue = cfg.Venues[0]
			}
			if !slices.Contains(cfg.Venues, venue) || !slices.Contains(cfg.Symbols, c.Code) {
				values = append(values, false)
				continue
			}
			key := [2]string{venue, c.Code}
			m, cached := cache[key]
			if !cached {
				m, err = ComputePerpMetrics(ctx, e.store, venue, c.Code, cfg.OIPeriod, now)
				if err != nil {
					failures = append(failures, err)
					values = append(values, false)
					continue
				}
				cache[key] = m
			}
			v := m.value(c.Metric)
			values = append(values, v != nil && matchComposite(c, *v))
		}
		satisfied := alert.Logic == "or" && slices.Contains(values, true)
		if alert.Logic != "or" {
			satisfied = len(values) > 0 && !slices.Contains(values, false)
		}
		triggered, err := e.store.ObserveComposite(ctx, alert, satisfied, now)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !triggered {
			continue
		}
		entry, err := e.store.RecordCompositeAlert(ctx, alert, now)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if e.hub != nil {
			e.hub.publish("alerts", nil, LiveEvent{Type: "alert_triggered", Data: entry}, "")
		}
		kind, code := compositeTarget(alert)
		e.push(ctx, entry, kind, code)
	}
	return errors.Join(failures...)
}
