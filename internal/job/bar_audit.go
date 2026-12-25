package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	ds "market-thermometer/internal/datasource"
)

// AuditBars 仅供独占数据库的 CLI 使用。逐只向通达信核对，未显式要求写入时只报告差异。
func (r *Runner) AuditBars(ctx context.Context, codes []string, from, to string, apply bool, w io.Writer) error {
	_, e1 := time.Parse(time.DateOnly, from)
	_, e2 := time.Parse(time.DateOnly, to)
	if e1 != nil || e2 != nil || from > to || len(codes) == 0 {
		return errors.New("用法：mt audit-bars -from YYYY-MM-DD -to YYYY-MM-DD [-apply] 600000 ...")
	}
	for _, code := range codes {
		if !ds.IsAShare(code) {
			return fmt.Errorf("无效股票代码 %q", code)
		}
	}
	for _, src := range r.runtime(ctx).stocks {
		if src.Name() != "tdx" {
			continue
		}
		for _, code := range codes {
			if err := r.auditStock(ctx, src, code, from, to, apply, w); err != nil {
				return fmt.Errorf("%s 核对中断：%w", code, err)
			}
		}
		fmt.Fprintf(w, "核对完成，共 %d 只，写入模式 %t\n", len(codes), apply)
		return nil
	}
	return errors.New("请先启用通达信个股数据源")
}

func (r *Runner) auditStock(ctx context.Context, src ds.StockSource, code, from, to string, apply bool, w io.Writer) error {
	local, sources, err := r.store.AuditBars(ctx, code, from, to)
	if err != nil {
		return err
	}
	old, err := r.store.StockExt(ctx, code)
	if err != nil {
		return err
	}
	have := map[string]ds.StockExt{}
	for _, e := range old {
		if e.Date < from || e.Date > to {
			continue
		}
		if _, ok := local[e.Date]; !ok {
			fmt.Fprintf(w, "%s %s 孤立扩展行，需核实缺口\n", code, e.Date)
		}
		have[e.Date] = e
	}
	if len(local) == 0 {
		return nil
	}
	bars, err := src.Bars(ctx, code, from, to)
	if err != nil {
		return err
	}
	ec, ok := src.(ds.ExtCollector)
	if !ok {
		return errors.New("来源缺少扩展字段")
	}
	fresh := map[string]ds.StockExt{}
	for _, e := range ec.TakeExt()[code] {
		fresh[e.Date] = e
	}
	mult := map[string]float64{}
	var fix []ds.StockExt
	for _, b := range bars {
		d := b.Date
		l, ok := local[d]
		if !ok {
			continue
		}
		delete(local, d)
		if b.Close <= 0 || math.Abs(l.Close-b.Close) > closeTolerance {
			fmt.Fprintf(w, "%s %s 收盘不符，跳过 %g / %g\n", code, d, l.Close, b.Close)
			continue
		}
		if sources[d] == "tencent" && l.Mult == 1 && b.Mult > 0 && b.Mult != 1 {
			fmt.Fprintf(w, "%s %s 除权乘数 1 → %g\n", code, d, b.Mult)
			mult[d] = b.Mult
		}
		a, e := have[d], fresh[d]
		if !decideOHLCFill(CrossPoint{code, d}, localPoint{close: &l.Close}, &b, &e).OK || e.Volume <= 0 {
			fmt.Fprintf(w, "%s %s 来源开高低或成交不完整，跳过扩展行\n", code, d)
			continue
		}
		if sources[d] == TDXPackSource && a.Volume > 0 {
			e.Volume, e.Amount = a.Volume, a.Amount // 保留盘后包的精确成交
		}
		if math.Abs(a.Open-e.Open) > closeTolerance || math.Abs(a.High-e.High) > closeTolerance || math.Abs(a.Low-e.Low) > closeTolerance || a.Volume != e.Volume || e.Amount > 0 && a.Amount != e.Amount {
			fmt.Fprintf(w, "%s %s 开高低、量额 %g %g %g %g %g → %g %g %g %g %g\n", code, d, a.Open, a.High, a.Low, a.Volume, a.Amount, e.Open, e.High, e.Low, e.Volume, e.Amount)
			fix = append(fix, ds.StockExt{Date: d, Open: e.Open, High: e.High, Low: e.Low, Volume: e.Volume, Amount: e.Amount})
		}
	}
	if len(local) > 0 {
		fmt.Fprintf(w, "%s 有 %d 天来源无日线，未核对\n", code, len(local))
	}
	if !apply {
		return nil
	}
	return r.store.RepairBars(ctx, code, mult, fix)
}
