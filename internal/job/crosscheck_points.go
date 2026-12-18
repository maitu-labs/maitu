package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	ds "market-thermometer/internal/datasource"
)

// ---- 指定日期核对与按点补开高低（T3 收尾）----
//
// 日常的多源交叉核对只看最近 365 天。主实例那批“只有收盘价、主源也给不出开高低”的日线都是上市首日，
// 远早于这个窗口。这里按“代码 + 日期”逐点核对：每个数据源取这一天的日线，和本地比收盘价；参考源（同花顺等，
// 不在 stocks.sources 主顺序里）顺带给出这一天的开高低与成交量。
//
// 按点补开高低只写本地“有这根日线、但没有开高低”的日子，并且要求来源的收盘价与本地一致、开高低自洽；
// 已有开高低的不覆盖，收盘价和除权乘数不动。

// SettingCrossCheckPoints：最近一次指定日期核对的结果（JSON，存 meta；与日常核对分开存，不覆盖它）。
const SettingCrossCheckPoints = "quality.crosscheck_points"

const (
	crossMaxPoints = 50
	closeTolerance = 0.0005 // 收盘价视为一致的绝对差（元）：本地与来源都是原始未复权价，最多 3 位小数
)

// CrossPoint 是一只证券的某个交易日。
type CrossPoint struct {
	Code string `json:"code"`
	Date string `json:"date"`
}

// 逐点核对的结果。
const (
	PointMatch         = "match"          // 双方都有，收盘价一致
	PointCloseDiff     = "close_diff"     // 双方都有，收盘价不一致
	PointSourceMissing = "source_missing" // 本地有、来源没有这一天
	PointLocalMissing  = "local_missing"  // 本地没有这一天
	PointError         = "error"          // 请求失败
)

// PointCheck 是一个数据源在一个点上的核对结果。开高低与成交量只有参考源会给。
type PointCheck struct {
	Code       string   `json:"code"`
	Date       string   `json:"date"`
	Src        string   `json:"src"`
	Reference  bool     `json:"reference,omitempty"`
	Status     string   `json:"status"`
	LocalClose *float64 `json:"localClose,omitempty"`
	LocalOHLC  bool     `json:"localOhlc"` // 本地这一天是否已有开高低
	Close      *float64 `json:"close,omitempty"`
	Open       *float64 `json:"open,omitempty"`
	High       *float64 `json:"high,omitempty"`
	Low        *float64 `json:"low,omitempty"`
	Volume     *float64 `json:"volume,omitempty"`
	Amount     *float64 `json:"amount,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// CrossPointsResult 是一次指定日期核对的结果。
type CrossPointsResult struct {
	At     time.Time    `json:"at"`
	Points []CrossPoint `json:"points"`
	Checks []PointCheck `json:"checks"`
}

// ValidCrossPoints 校验并去重（代码 6 位数字、日期 YYYY-MM-DD，最多 50 个），按代码、日期排序。
func ValidCrossPoints(points []CrossPoint) ([]CrossPoint, error) {
	if len(points) == 0 {
		return nil, errors.New("没有要核对的日期")
	}
	if len(points) > crossMaxPoints {
		return nil, fmt.Errorf("一次最多核对 %d 个日期", crossMaxPoints)
	}
	seen := map[CrossPoint]bool{}
	var out []CrossPoint
	for _, p := range points {
		if len(p.Code) != 6 || !allDigits(p.Code) {
			return nil, fmt.Errorf("证券代码应为 6 位数字：%q", p.Code)
		}
		if _, err := time.Parse(time.DateOnly, p.Date); err != nil {
			return nil, fmt.Errorf("日期应为 YYYY-MM-DD：%q", p.Date)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].Date < out[j].Date
	})
	return out, nil
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// StartCrossCheckPoints 在后台按“代码 + 日期”逐点核对本地日线与各数据源（含参考源），不受 365 天窗口限制。
func (r *Runner) StartCrossCheckPoints(points []CrossPoint) (*Status, error) {
	points, err := ValidCrossPoints(points)
	if err != nil {
		return nil, err
	}
	ctx := r.withRuntime(context.Background())
	if len(r.runtime(ctx).stocks) == 0 {
		return nil, ErrNoStockSource
	}
	ctx, id, err := r.begin(ctx, "crosscheck")
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go func() {
		state, detail := "done", "指定日期核对完成"
		if err := r.crossCheckPoints(ctx, points); err != nil {
			state, detail = "failed", err.Error()
			r.logf("✗ %v", err)
		}
		r.finish(id, state, detail)
	}()
	return initial, nil
}

// localPoint 是本地这一天的收盘价与是否已有开高低。
type localPoint struct {
	close   *float64
	hasOHLC bool
}

func (r *Runner) localPoints(ctx context.Context, points []CrossPoint) (map[CrossPoint]localPoint, error) {
	out := map[CrossPoint]localPoint{}
	byCode := map[string][]CrossPoint{}
	for _, p := range points {
		byCode[p.Code] = append(byCode[p.Code], p)
	}
	for code, ps := range byCode {
		bars, err := r.store.StockBars(ctx, code, "")
		if err != nil {
			return nil, err
		}
		ext, err := r.store.StockExt(ctx, code)
		if err != nil {
			return nil, err
		}
		closes := make(map[string]float64, len(bars))
		for _, b := range bars {
			closes[b.Date] = b.Close
		}
		ohlc := map[string]bool{}
		for _, e := range ext {
			ohlc[e.Date] = e.High > 0
		}
		for _, p := range ps {
			lp := localPoint{hasOHLC: ohlc[p.Date]}
			if c, ok := closes[p.Date]; ok {
				lp.close = &c
			}
			out[p] = lp
		}
	}
	return out, nil
}

func (r *Runner) crossCheckPoints(ctx context.Context, points []CrossPoint) error {
	local, err := r.localPoints(ctx, points)
	if err != nil {
		return err
	}
	refs := r.referenceStockSources(ctx)
	sources := append(slices.Clone(r.runtime(ctx).stocks), refs...)
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(points)*len(sources), 0, "crosscheck" })
	r.logf("指定日期核对：%d 个日期，%d 个数据源（不受 %d 天窗口限制，以本地为基准）", len(points), len(sources), qualityWindowDays)
	res := CrossPointsResult{At: r.now(), Points: points}
	for i, src := range sources {
		ref := i >= len(sources)-len(refs)
		fails := 0
		for _, p := range points {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.update(func(s *Status) { s.Done++ })
			pc := PointCheck{Code: p.Code, Date: p.Date, Src: src.Name(), Reference: ref, LocalClose: local[p].close, LocalOHLC: local[p].hasOHLC}
			if fails >= crossMaxErrors {
				pc.Status, pc.Error = PointError, "前面连续失败，跳过"
				res.Checks = append(res.Checks, pc)
				continue
			}
			bar, ext, err := r.sourcePoint(ctx, src, ref, p)
			switch {
			case err != nil:
				fails++
				pc.Status, pc.Error = PointError, truncateStr(err.Error(), 200)
			case pc.LocalClose == nil:
				fails = 0
				pc.Status = PointLocalMissing
			case bar == nil:
				fails = 0
				pc.Status = PointSourceMissing
			default:
				fails = 0
				pc.Status = PointMatch
				if math.Abs(bar.Close-*pc.LocalClose) > closeTolerance {
					pc.Status = PointCloseDiff
				}
			}
			if bar != nil {
				c := bar.Close
				pc.Close = &c
			}
			if ext != nil {
				pc.Open, pc.High, pc.Low, pc.Volume, pc.Amount = f64(ext.Open), f64(ext.High), f64(ext.Low), f64(ext.Volume), f64(ext.Amount)
			}
			res.Checks = append(res.Checks, pc)
			r.logf("%s %s %s：%s", p.Code, p.Date, src.Name(), pointText(pc))
		}
	}
	return r.store.SaveJSON(ctx, SettingCrossCheckPoints, res)
}

func f64(v float64) *float64 { return &v }

func fmtPtr(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%g", *v)
}

func pointText(pc PointCheck) string {
	label := map[string]string{PointMatch: "收盘价一致", PointCloseDiff: "收盘价不一致", PointSourceMissing: "来源没有这一天",
		PointLocalMissing: "本地没有这一天", PointError: "请求失败"}[pc.Status]
	s := fmt.Sprintf("%s（本地收 %s，来源收 %s", label, fmtPtr(pc.LocalClose), fmtPtr(pc.Close))
	if pc.High != nil {
		s += fmt.Sprintf("，开 %s 高 %s 低 %s 量 %s", fmtPtr(pc.Open), fmtPtr(pc.High), fmtPtr(pc.Low), fmtPtr(pc.Volume))
	}
	s += "）"
	if pc.Error != "" {
		s += "：" + pc.Error
	}
	return s
}

// sourcePoint 从一个数据源取一个点的日线；参考源顺带取这一天的开高低（运行时数据源的扩展字段留给例行同步保存，不在这里取走）。
func (r *Runner) sourcePoint(ctx context.Context, src ds.StockSource, ref bool, p CrossPoint) (*ds.StockBar, *ds.StockExt, error) {
	bars, err := src.Bars(ctx, p.Code, p.Date, p.Date)
	if err != nil {
		return nil, nil, err
	}
	var bar *ds.StockBar
	for i := range bars {
		if bars[i].Date == p.Date {
			bar = &bars[i]
		}
	}
	if !ref {
		return bar, nil, nil
	}
	ec, ok := src.(ds.ExtCollector)
	if !ok {
		return bar, nil, nil
	}
	var ext *ds.StockExt
	for _, e := range ec.TakeExt()[p.Code] {
		if e.Date == p.Date {
			e := e
			ext = &e
		}
	}
	return bar, ext, nil
}

// ---- 按点补开高低 ----

// OHLCFillDecision 是一个点能不能用来源的开高低补上，以及原因。
type OHLCFillDecision struct {
	Point  CrossPoint `json:"point"`
	OK     bool       `json:"ok"`
	Reason string     `json:"reason"`
}

// decideOHLCFill 判断能否补：本地有这根日线、还没有开高低；来源有这一天，收盘价与本地一致，
// 开高低齐全、为正，并且 低 ≤ min(开, 收) ≤ max(开, 收) ≤ 高。
func decideOHLCFill(p CrossPoint, lp localPoint, bar *ds.StockBar, ext *ds.StockExt) OHLCFillDecision {
	d := OHLCFillDecision{Point: p}
	switch {
	case lp.close == nil:
		d.Reason = "本地没有这一天的日线"
	case lp.hasOHLC:
		d.Reason = "本地已有开高低，不覆盖"
	case bar == nil || ext == nil:
		d.Reason = "来源没有这一天的开高低"
	case math.Abs(bar.Close-*lp.close) > closeTolerance:
		d.Reason = fmt.Sprintf("收盘价不一致（本地 %g，来源 %g）", *lp.close, bar.Close)
	case !(ext.Open > 0 && ext.High > 0 && ext.Low > 0) || ext.Low > math.Min(ext.Open, bar.Close)+closeTolerance ||
		ext.High < math.Max(ext.Open, bar.Close)-closeTolerance:
		d.Reason = fmt.Sprintf("来源开高低不自洽（开 %g 高 %g 低 %g 收 %g）", ext.Open, ext.High, ext.Low, bar.Close)
	default:
		d.OK, d.Reason = true, "收盘价一致，开高低自洽"
	}
	return d
}

// StartOHLCFillPoints 用指定数据源（一般是参考源）按点补开高低：逐点重新核对，满足 decideOHLCFill 才写，
// 只写开高低与成交量，不改收盘价和除权乘数，已有开高低的不覆盖。
func (r *Runner) StartOHLCFillPoints(source string, points []CrossPoint) (*Status, error) {
	points, err := ValidCrossPoints(points)
	if err != nil {
		return nil, err
	}
	ctx := r.withRuntime(context.Background())
	var src ds.StockSource
	ref := false
	refs := r.referenceStockSources(ctx)
	for i, s := range append(slices.Clone(r.runtime(ctx).stocks), refs...) {
		if s.Name() == source {
			src, ref = s, i >= len(r.runtime(ctx).stocks)
		}
	}
	if src == nil {
		return nil, fmt.Errorf("数据源 %q 未配置为个股数据源", source)
	}
	if !ref {
		return nil, fmt.Errorf("按点补开高低只接受参考数据源（如同花顺）；主数据源请用“补齐开高低”")
	}
	ctx, id, err := r.begin(ctx, "ohlc-fill")
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go func() {
		state, detail := "done", "按点补开高低完成"
		n, err := r.ohlcFillPoints(ctx, src, points)
		switch {
		case err != nil:
			state, detail = "failed", err.Error()
			r.logf("✗ %v", err)
		default:
			detail = fmt.Sprintf("按点补开高低：%d 个日期里补了 %d 个", len(points), n)
		}
		r.finish(id, state, detail)
	}()
	return initial, nil
}

func (r *Runner) ohlcFillPoints(ctx context.Context, src ds.StockSource, points []CrossPoint) (int, error) {
	local, err := r.localPoints(ctx, points)
	if err != nil {
		return 0, err
	}
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(points), 0, "ohlc-fill" })
	r.logf("按点补开高低：%d 个日期，来源 %s；只补本地只有收盘价、且来源收盘价一致的日子", len(points), src.Name())
	fill := map[string][]ds.StockExt{}
	n, fails := 0, 0
	for _, p := range points {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		r.update(func(s *Status) { s.Done++ })
		bar, ext, err := r.sourcePoint(ctx, src, true, p)
		if err != nil {
			fails++
			r.logf("✗ %s %s：%v", p.Code, p.Date, err)
			if fails >= crossMaxErrors {
				return n, fmt.Errorf("%s 连续 %d 次失败，停止（已补的保留）", src.Name(), fails)
			}
			continue
		}
		fails = 0
		d := decideOHLCFill(p, local[p], bar, ext)
		if !d.OK {
			r.logf("跳过 %s %s：%s", p.Code, p.Date, d.Reason)
			continue
		}
		fill[p.Code] = append(fill[p.Code], ds.StockExt{Date: p.Date, Open: ext.Open, High: ext.High, Low: ext.Low, Volume: ext.Volume, Amount: ext.Amount})
		r.logf("✓ %s %s：开 %g 高 %g 低 %g 收 %g 量 %g（%s）", p.Code, p.Date, ext.Open, ext.High, ext.Low, bar.Close, ext.Volume, src.Name())
		n++
	}
	if len(fill) > 0 {
		if err := r.store.FillStockExtOHLC(ctx, fill); err != nil {
			return 0, err
		}
		r.stocksUpdated()
	}
	r.logf("按点补开高低：补了 %d 个日期", n)
	return n, nil
}
