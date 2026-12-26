package job

import (
	"context"
	"errors"
	"fmt"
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
	return d.metrics, nil
}

// evaluatePerp 同时生成告警值、面板依据和可展示的最新结算。曲线窗口不参与当前判断。
// 输入均按时间升序，先截取统一的三天，再按该段内实测结算间隔重算年化。
func evaluatePerp(rates []store.FundingRatePoint, oi []DerivativesOI, basis []DerivativesBasis, venue, oiPeriod string, now time.Time) (PerpMetrics, []DerivativesSignal, *DerivativesFunding) {
	from := now.Add(-perpLookbackDays * 24 * time.Hour).UnixMilli()
	funding := buildDerivativesFunding(perpSince(rates, from, func(p store.FundingRatePoint) int64 { return p.T }))
	oi = perpSince(oi, from, func(p DerivativesOI) int64 { return p.T })
	basis = perpSince(basis, from, func(p DerivativesBasis) int64 { return p.T })
	var out PerpMetrics
	var settled *DerivativesFunding
	const noFunding = "近 12 小时无资金费率结算"
	var missing []string
	fresh := func(t int64, age time.Duration) bool { return t > 0 && now.UnixMilli()-t <= age.Milliseconds() }
	if n := len(funding); n > 0 && fresh(funding[n-1].T, perpFundingMaxAge) {
		settled = &funding[n-1]
		if a := settled.Annualized; a != nil {
			out.FundingAnnual = new(*a * 100)
		}
	} else {
		missing = append(missing, noFunding)
	}
	periodMS := perpOIPeriodMS[oiPeriod]
	if periodMS <= 0 {
		periodMS = time.Hour.Milliseconds()
	}
	oiAge := max(perpBarMaxAge, 3*time.Duration(periodMS)*time.Millisecond)
	if n := len(oi); n > 0 && fresh(oi[n-1].T, oiAge) {
		latest := oi[n-1]
		ts := make([]int64, n)
		for i := range oi {
			ts[i] = oi[i].T
		}
		if idx := nearestIndex(ts, latest.T-24*time.Hour.Milliseconds(), periodMS); idx >= 0 && oi[idx].OIUSD > 0 {
			out.OIGrowth24h = new((latest.OIUSD/oi[idx].OIUSD - 1) * 100)
		}
	} else {
		missing = append(missing, fmt.Sprintf("近 %.0f 小时无持仓量", oiAge.Hours()))
	}
	if n := len(basis); n > 0 && fresh(basis[n-1].T, perpBarMaxAge) {
		out.BasisPct = new(basis[n-1].BasisPct * 100)
	} else {
		missing = append(missing, "近 3 小时无同所基差")
	}

	signals := []DerivativesSignal{}
	if settled != nil {
		out.Signal = new(float64)
	}
	if len(missing) > 0 {
		signals = append(signals, DerivativesSignal{Kind: "overheat", Venue: venue, Status: signalInsufficient, Reasons: missing})
	} else if heat, ok := evalOverheat(funding, oi, basis, venue, periodMS); ok {
		signals = append(signals, heat)
		if heat.Status == signalTriggered {
			*out.Signal = 1
		}
	}
	// 冰点只看费率，即使持仓或基差断档也要独立判断。
	if settled == nil {
		signals = append(signals, DerivativesSignal{Kind: "freeze", Venue: venue, Status: signalInsufficient, Reasons: []string{noFunding}})
	} else if cold, ok := evalFreeze(funding, venue); ok {
		signals = append(signals, cold)
		if cold.Status == signalTriggered {
			*out.Signal = -1
		}
	}
	return out, signals, settled
}

func perpSince[T any](points []T, from int64, stamp func(T) int64) []T {
	for len(points) > 0 && stamp(points[0]) < from {
		points = points[1:]
	}
	return points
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
