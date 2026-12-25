package job

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/indicator"
	"market-thermometer/internal/market"
	"market-thermometer/internal/perf"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

func (r *Runner) RunCustomBacktest(ctx context.Context, spec backtest.CustomSpec, refresh bool) (backtest.CustomResult, error) {
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		return backtest.CustomResult{}, err
	}
	pts, spec, err := r.customBacktestPoints(ctx, spec, refresh)
	if err != nil {
		return backtest.CustomResult{}, err
	}
	if spec.Plugin != "" {
		bars := make([]ext.StrategyBar, 0, len(pts))
		points := make([]backtest.CustomSeriesPoint, 0, len(pts))
		for _, point := range pts {
			if spec.To != "" && point.Date > spec.To {
				continue
			}
			high, low := max(point.High, point.Close), point.Low
			if low <= 0 || low > point.Close || math.IsNaN(low) {
				low = point.Close
			}
			bars = append(bars, ext.StrategyBar{Date: point.Date, Close: point.Close, High: high, Low: low, Volume: point.Volume})
			points = append(points, point)
		}
		positions, err := ext.RunStrategy(ctx, spec.Plugin, bars, spec.PluginSettings)
		if err != nil {
			return backtest.CustomResult{}, err
		}
		return backtest.RunTargetPositions(points, positions, spec), nil
	}
	return backtest.RunCustom(pts, spec), nil
}

func (r *Runner) ScanCustomBacktest(ctx context.Context, spec backtest.CustomSpec, axes []backtest.ScanAxis) (backtest.ScanResult, error) {
	if spec.Rotation != nil || spec.Plugin != "" {
		return backtest.ScanResult{}, fmt.Errorf("参数扫描适用于单标的策略")
	}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		return backtest.ScanResult{}, err
	}
	pts, spec, err := r.customBacktestPoints(ctx, spec, true)
	if err != nil {
		return backtest.ScanResult{}, err
	}
	return backtest.ScanCustom(ctx, pts, spec, axes)
}

func (r *Runner) customBacktestPoints(ctx context.Context, spec backtest.CustomSpec, refresh bool) ([]backtest.CustomSeriesPoint, backtest.CustomSpec, error) {
	if spec.RiskFree == perf.RiskFreeBond {
		yields, err := LoadBondRiskFree(ctx, r.store, r.runtime(ctx).hub)
		if err != nil {
			return nil, spec, err
		}
		spec.BondYields = yields
	}
	// 加载生效参数的大盘温度/估值序列（供 index 目标或个股叠加大盘择时使用）
	thermoByDate := map[string][2]float64{}
	p, err := r.store.ActiveParams(ctx, r.now())
	if err == nil {
		if days, derr := r.store.Scores(ctx, market.CN.ID, p.Version(), "", ""); derr == nil {
			for _, d := range days {
				thermoByDate[d.Date] = [2]float64{d.TS, d.V}
			}
		}
	}

	var pts []backtest.CustomSeriesPoint
	kind := spec.Target.Kind
	if kind == "" || kind == "index" {
		spec.Target.Kind = "index"
		spec.Target.Code = strings.TrimSpace(spec.Target.Code)
		if spec.Target.Code == "" {
			spec.Target.Code = "000300"
		}
		def, ok := datasource.LookupStrategyIndex(spec.Target.Code)
		if !ok {
			return nil, spec, fmt.Errorf("未知的回测指数：%s", spec.Target.Code)
		}
		if spec.Target.Name == "" {
			spec.Target.Name = def.Name
		}
		bars, err := r.LoadStrategyIndex(ctx, def.Code, spec.From, spec.To, refresh)
		if err != nil {
			return nil, spec, err
		}
		if len(bars) == 0 {
			return nil, spec, fmt.Errorf("%s 缺少可用历史日线", def.Name)
		}
		var indexedPE []float64
		if def.Code == "000300" {
			if r.runtime(ctx).hub != nil {
				days, _, err := LoadDaysHistory(ctx, r.store, r.runtime(ctx).hub, market.CN, p)
				if IsHistoryPending(err) {
					return nil, spec, err // 温度历史还缺广度：不拿三维的温度去回测带温度条件的策略
				}
				if err == nil {
					for _, d := range days {
						thermoByDate[d.Date] = [2]float64{d.TS, d.V}
					}
				}
			}
			coverage, err := r.store.Coverage(ctx)
			if err != nil {
				return nil, spec, err
			}
			var route []string
			if hub := r.runtime(ctx).hub; hub != nil {
				route = hub.Route(datasource.CNHS300PE)
			}
			pes, _, err := LoadMetricRange(ctx, r.store, datasource.CNHS300PE, route, coverage, "", "")
			if err != nil {
				return nil, spec, err
			}
			closes := make([]datasource.Point, len(bars))
			for i, bar := range bars {
				closes[i] = datasource.Point{Date: bar.Date, Value: bar.Close}
			}
			input := engine.Align(map[market.Role][]datasource.Point{market.RoleClose: closes, market.RolePE: pes}, p.MaxFillDays)
			fallback, err := readHS300PEFallback(ctx, r.store, input.Dates)
			if err != nil {
				return nil, spec, err
			}
			applyHS300PE(&input, pes, fallback)
			indexedPE = indicator.Shift(input.Series[market.RolePE], 1)
		}
		pts = make([]backtest.CustomSeriesPoint, 0, len(bars))
		for i, d := range bars {
			pe := math.NaN()
			if i < len(indexedPE) {
				pe = indexedPE[i]
			}
			ts, v := math.NaN(), math.NaN()
			if score, ok := thermoByDate[d.Date]; ok {
				ts, v = score[0], score[1]
			}
			open, high, low := d.Close, d.Close, d.Close
			fallback := !d.HasRange()
			if !fallback {
				high, low = d.High, d.Low
				if d.Open > 0 {
					open = d.Open
				}
			}
			pts = append(pts, backtest.CustomSeriesPoint{
				Date:         d.Date,
				Open:         open,
				Close:        d.Close,
				High:         high,
				Low:          low,
				OHLCFallback: fallback,
				ThermoTS:     ts,
				ThermoV:      v,
				PE:           pe,
				PB:           math.NaN(),
			})
		}
	} else if kind == store.SecStock || kind == store.SecFund {
		code := spec.Target.Code
		bars, err := r.store.StockBars(ctx, code, "")
		if err != nil {
			return nil, spec, err
		}
		if refresh && r.HasStockSource() {
			bars, err = r.refreshStrategyBars(ctx, code, kind, spec.To, bars)
			if err != nil {
				return nil, spec, err
			}
		}
		if err := r.ensureCodeHistory(ctx, code, len(bars) > 0); err != nil {
			return nil, spec, err
		}
		if len(bars) == 0 {
			return nil, spec, fmt.Errorf("未找到该标的的历史日线数据")
		}
		if names, nerr := r.store.SecurityNames(ctx, []store.Security{{Kind: kind, Code: code}}); nerr == nil {
			spec.ExecutionName = names[kind+":"+code]
			if spec.Target.Name == "" {
				spec.Target.Name = spec.ExecutionName
			}
		}
		dates, closes, mults := make([]string, len(bars)), make([]float64, len(bars)), make([]float64, len(bars))
		for i, b := range bars {
			dates[i], closes[i], mults[i] = b.Date, b.Close, b.Mult
		}
		hfq := portfolio.HFQ(dates, closes, mults)
		extMap := map[string]datasource.StockExt{}
		if exts, eerr := r.store.StockExt(ctx, code); eerr == nil {
			for _, e := range exts {
				extMap[e.Date] = e
			}
		}
		pts = make([]backtest.CustomSeriesPoint, 0, len(bars))
		reports, err := r.store.FundamentalsForStock(ctx, code)
		if err != nil {
			return nil, spec, err
		}
		dividends, err := r.store.CashDividendsForStock(ctx, code)
		if err != nil {
			return nil, spec, err
		}
		actions := store.NewCorpActions()
		for i, b := range bars {
			if i > 0 {
				actions.AddBar(code, b.Date, b.Mult, bars[i-1].Close)
			}
		}
		for _, d := range dividends {
			actions.AddDividend(code, d.ExDate, d.CashPerShare)
		}
		var report datasource.Fundamental
		reportIndex := 0
		end := datasource.LatestFinalDate(r.now())
		for _, b := range bars {
			if b.Date > end {
				continue
			}
			for reportIndex < len(reports) && reports[reportIndex].Published < b.Date {
				if reports[reportIndex].ReportDate >= report.ReportDate {
					report = reports[reportIndex]
				}
				reportIndex++
			}
			yield := report.DivYieldTTM
			if b.Close > 0 && len(dividends) > 0 {
				// 历史现金分红按除权日后的送转股本折算到当日股本口径（P9-A2）
				if cash := actions.CashTTM(code, b.Date); cash > 0 {
					yield = new(cash / b.Close * 100)
				}
			}
			tsVal, vVal := math.NaN(), math.NaN()
			if tv, ok := thermoByDate[b.Date]; ok {
				tsVal, vVal = tv[0], tv[1]
			}
			pe, pb := math.NaN(), math.NaN()
			hi, lo, vol := hfq[b.Date], hfq[b.Date], 0.0
			var volumeKnown bool
			if e, ok := extMap[b.Date]; ok {
				if e.PETTM != nil && *e.PETTM > 0 {
					pe = *e.PETTM
				}
				if e.PB != nil && *e.PB > 0 {
					pb = *e.PB
				}
				hi, lo = adjustedStockRange(e, b.Close, hfq[b.Date])
				vol = e.Volume
				volumeKnown = e.Open > 0 || e.Volume > 0 || e.Amount > 0
			}
			pts = append(pts, backtest.CustomSeriesPoint{
				Date:        b.Date,
				Close:       hfq[b.Date],
				High:        hi,
				Low:         lo,
				Volume:      vol,
				VolumeKnown: volumeKnown,
				RawClose:    b.Close,
				Mult:        b.Mult,
				ThermoTS:    tsVal,
				ThermoV:     vVal,
				PE:          pe,
				PB:          pb,
				ROE:         report.ROE,
				ProfitYoY:   report.ProfitYoY,
				DebtRatio:   report.DebtRatio,
				DivYieldTTM: yield,
			})
		}
	} else if kind == "crypto" {
		return r.cryptoBacktestPoints(ctx, spec)
	} else {
		return nil, spec, fmt.Errorf("不支持的标的类型：%s", kind)
	}

	return pts, spec, r.applyStrategyBenchmark(ctx, pts, spec, refresh)
}

func (r *Runner) refreshStrategyBars(ctx context.Context, code, kind, to string, bars []datasource.StockBar) ([]datasource.StockBar, error) {
	from, end := "2010-01-01", datasource.LatestFinalDate(r.now())
	if to != "" {
		end = min(end, to)
	}
	// 只有近期一段的（首次初始化第一遍取的、或个股页按需取的）：回测要用长历史，当场从头取一遍。
	shallow := false
	if codes, err := r.store.ShallowCodes(ctx); err == nil {
		shallow = codes[code]
	}
	if shallow || len(bars) == 0 {
		// 只有近期一段的、清单里还没有日线的（例如第一遍不取的场内基金）都从全市场同步的起点取到最新：
		// 取下来就算“历史取全了”。从 2010 年取的话，取完马上又被判成只有近期一段，回测照样被拒、重试还要再取。
		shallow = true
		from, end = stockFetchFrom, datasource.LatestFinalDate(r.now())
	} else {
		last := bars[len(bars)-1].Date
		if last >= end {
			return bars, nil
		}
		if date, err := time.Parse(time.DateOnly, last); err == nil {
			from = date.AddDate(0, 0, -10).Format(time.DateOnly)
		}
	}
	timeout := 6 * time.Second
	if shallow {
		timeout = 20 * time.Second // 十几页日线，慢网络下 6 秒不够
	}
	fctx, cancel := context.WithTimeout(ctx, timeout)
	_, _ = r.FetchStockRange(fctx, code, kind, from, end)
	cancel()
	return r.store.StockBars(ctx, code, "")
}

// ensureCodeHistory 在读本地数据做回测之前确认这只证券的历史是完整的；不完整时返回 ErrHistoryPending（暂时的状态，
// 调用方不该把它存成“不可用”）：
//   - 只有近期一段日线（按需取数、首次初始化第一遍留下的）；
//   - 长历史还没就绪、本地一根日线都没有（例如第一遍不取的场内基金）：不报“未找到日线”，那会被当成算不出来；
//   - 日线补全了、估值还没按完整历史重算：先在本地把这一只重算掉（不联网），算不完才报。早期的 PE / PB
//     是空的时候，带估值条件的策略会当成“不满足”，回测照样出一份看上去正常的结果。
//
// 手动回测（refresh）在这之前已经当场把日线从头取过一遍（refreshStrategyBars），取下来了这里就放行。
func (r *Runner) ensureCodeHistory(ctx context.Context, code string, hasBars bool) error {
	if !hasBars {
		if r.historyPending(ctx) != nil {
			return ErrHistoryPending{Code: code}
		}
		return nil
	}
	if codes, err := r.store.ShallowCodes(ctx); err == nil && codes[code] {
		return ErrHistoryPending{Code: code}
	}
	redo, err := r.store.ValuationRedoCodes(ctx)
	if err != nil || !redo[code] {
		return nil
	}
	if _, err := r.recomputeValuationCodes(ctx, context.WithoutCancel(ctx), map[string]bool{code: true}); err != nil {
		return err
	}
	if redo, err := r.store.ValuationRedoCodes(ctx); err == nil && redo[code] {
		return ErrHistoryPending{Code: code}
	}
	return nil
}

func adjustedStockRange(ext datasource.StockExt, close, adjustedClose float64) (float64, float64) {
	if close <= 0 {
		return adjustedClose, adjustedClose
	}
	open, low := ext.Open, ext.Low
	if open <= 0 || math.IsNaN(open) {
		open = close
	}
	if low <= 0 || math.IsNaN(low) {
		low = min(open, close)
	}
	high := ext.High
	if math.IsNaN(high) {
		high = 0
	}
	scale := adjustedClose / close
	return max(high, open, close) * scale, min(low, open, close) * scale
}
