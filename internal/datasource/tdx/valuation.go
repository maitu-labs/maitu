package tdx

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/proto"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdxfin"
)

// 估值原料（V-D，实现 ds.ValuationSource 与 ds.ShareCollector）：
//   - 股本变迁来自除权除息表（GetXDXRInfo，与日线同一协议）：股本变化、送配股上市、增发、回购等类别带
//     变动后总股本 / 流通股本（万股）；除权除息类别的送转、配股比例作为除权日起的股本乘数（新股登记通常晚一天）。
//     实测（2026-12-10，测试机）：每只约 0.3 秒；日常同步拉日线时已顺带取得，不额外请求。
//   - 财报来自通达信专业财务数据文件（tdxfin，HTTP），按报告期整市场下载。

// FinFiles 实现 ds.ValuationSource：列出有数据的报告期文件。
func (s *Source) FinFiles(ctx context.Context) ([]ds.FinFile, error) {
	files, err := s.fin.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ds.FinFile, 0, len(files))
	for _, f := range files {
		if f.HasData() {
			out = append(out, ds.FinFile{Name: f.Name, Period: f.Period, Hash: f.MD5, Size: f.Size})
		}
	}
	return out, nil
}

// FinReports 实现 ds.ValuationSource。
func (s *Source) FinReports(ctx context.Context, f ds.FinFile) ([]ds.FinReport, error) {
	return s.fin.Fetch(ctx, tdxfin.File{Name: f.Name, Period: f.Period, MD5: f.Hash, Size: f.Size})
}

// ShareChanges 实现 ds.ValuationSource：单独查询一只股票的股本变迁（回填时用；日常同步顺带取得）。
func (s *Source) ShareChanges(ctx context.Context, code string) (out []ds.ShareChange, err error) {
	if ds.KindOf(code) != ds.KindStock {
		return nil, fmt.Errorf("tdx: 不是股票代码 %q", code)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	started := time.Now()
	defer func() { ds.RecordTCPHealth(ctx, ds.TDXHealthHost, started, err) }()
	var x *proto.GetXDXRInfoReply
	err = s.withClient(ctx, barAttempts, func(c *gotdx.Client) (err error) {
		x, err = c.GetXDXRInfo(market(code), code)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("tdx %s 股本：%w", code, err)
	}
	return shareChanges(x.List), nil
}

// TakeShares 实现 ds.ShareCollector。
func (s *Source) TakeShares() map[string][]ds.ShareChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.shares
	s.shares = nil
	return out
}

// shareChanges 从除权除息表取出股本记录（股）与除权除息事件（送转比例、每股派现），按日期升序；
// 同一天多条时，股本记录排在除权事件之后。
func shareChanges(items []proto.XDXRItem) []ds.ShareChange {
	var out []ds.ShareChange
	for _, it := range items {
		d := it.Date.Format(time.DateOnly)
		switch {
		case it.Category == 1:
			b, cash := (f32(it.Songzhuangu)+f32(it.Peigu))/10, f32(it.Fenhong)/10
			if b > 0 || cash > 0 {
				out = append(out, ds.ShareChange{Date: d, Bonus: round6(b), Cash: round6(cash)})
			}
		case it.PostTotalShares != nil && *it.PostTotalShares > 0:
			out = append(out, ds.ShareChange{Date: d, Total: f32(it.PostTotalShares) * 1e4, Float: f32(it.PostFloatShares) * 1e4})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Total == 0 && out[j].Total > 0
	})
	return out
}
