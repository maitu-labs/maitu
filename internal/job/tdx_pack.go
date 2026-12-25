package job

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdxpack"
	"market-thermometer/internal/store"
)

// TDXPackSource 是盘后包落库时写入 stock_bar.source 的来源标记。
const TDXPackSource = "tdxpack"

// TDXPackReport 是一次盘后包同步的统计（P10-A1）。
type TDXPackReport struct {
	Date             string        `json:"date"`
	PackRows         int           `json:"packRows"`         // 包内有价记录（沪深北全部证券，含指数等）
	Matched          int           `json:"matched"`          // 匹配到本地 stock_list 的沪深个股 / 场内基金
	Suspended        int           `json:"suspended"`        // 成交量为 0（停牌），不写入
	BarsKept         int           `json:"barsKept"`         // 本地当日已有日线，保留原 close / mult
	BarsInserted     int           `json:"barsInserted"`     // 新写入的日线
	ExRights         int           `json:"exRights"`         // 新写入日线中按昨收比值识别出的除权日
	ExtSaved         int           `json:"extSaved"`         // 写入 / 更新的 OHLCV 扩展行
	SkippedNoHistory int           `json:"skippedNoHistory"` // 本地近一年没有日线（新上市 / 从未同步），留给常规同步补全历史
	SkippedGap       int           `json:"skippedGap"`       // 本地日线有缺口且昨收对不上，留给常规同步
	DryRun           bool          `json:"dryRun"`
	ExRightsSample   []ExRightsHit `json:"exRightsSample,omitempty"`
}

// ExRightsHit 是识别出的除权样本（用于人工核对）。
type ExRightsHit struct {
	Code      string  `json:"code"`
	PrevDate  string  `json:"prevDate"`
	PrevClose float64 `json:"prevClose"` // 本地上一根收盘价
	RefClose  float64 `json:"refClose"`  // 盘后包昨收（除权参考价）
	Mult      float64 `json:"mult"`
}

// TDXPackSyncer 把通达信盘后包按 stock_bar 既有口径增量落库。
type TDXPackSyncer struct {
	st    *store.Store
	fetch func(ctx context.Context, date string) ([]tdxpack.Row, error)
	now   func() time.Time
}

func NewTDXPackSyncer(st *store.Store, fetch func(ctx context.Context, date string) ([]tdxpack.Row, error)) *TDXPackSyncer {
	return &TDXPackSyncer{st: st, fetch: fetch, now: time.Now}
}

// 比值落在 1±multTolerance 内视为未除权（价格四舍五入误差）。
const multTolerance = 5e-4

// SyncDate 同步某交易日的盘后包。规则（保护复权链路）：
//   - 只接收本地 stock_list 中的沪深个股 / 场内基金，且交易所前缀须一致（sh000001 指数 ≠ sz000001 平安银行）；
//   - 本地当日已有日线：stock_bar 一律不覆盖（保留原 mult），只更新 OHLCV 扩展字段；
//   - 新日线：mult = 本地上一根收盘 ÷ 包内昨收（交易所除权参考价）；比值≈1 记 1；
//     比值 >1 且本地上一根正好是前一交易日才认定为除权日；其余（缺口、异常）跳过交给常规同步；
//   - 本地近一年没有任何日线的代码跳过（避免推进 last_date 导致常规增量漏掉历史）。
func (s *TDXPackSyncer) SyncDate(ctx context.Context, date string, dryRun bool) (TDXPackReport, error) {
	rep := TDXPackReport{Date: date, DryRun: dryRun}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return rep, fmt.Errorf("日期须为 YYYY-MM-DD：%q", date)
	}
	if last := ds.LatestFinalDate(s.now()); date > last {
		return rep, fmt.Errorf("%s 尚未定稿（最新已定稿日 %s）", date, last)
	}
	rows, err := s.fetch(ctx, date)
	if err != nil {
		return rep, err
	}
	rep.PackRows = len(rows)
	list, err := s.st.StockList(ctx)
	if err != nil {
		return rep, err
	}
	known := make(map[string]bool, len(list))
	for _, x := range list {
		known[x.Code] = true
	}
	existing, err := s.st.StockBarsOnDate(ctx, date)
	if err != nil {
		return rep, err
	}
	prevs, err := s.st.LatestStockBarsBefore(ctx, date, 400)
	if err != nil {
		return rep, err
	}
	prevTD, err := s.st.PrevTradingDay(ctx, date)
	if err != nil {
		return rep, err
	}
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for _, r := range rows {
		if r.Date != date || ds.MarketPrefix(r.Code) != r.Market || ds.KindOf(r.Code) == "" || !known[r.Code] {
			continue
		}
		rep.Matched++
		if r.Volume <= 0 {
			rep.Suspended++
			continue
		}
		e := ds.StockExt{Date: date, Open: r.Open, High: math.Max(r.High, math.Max(r.Open, r.Close)),
			Low: positiveMin(r.Low, r.Open, r.Close), Volume: r.Volume, Amount: r.Amount}
		if _, ok := existing[r.Code]; ok {
			rep.BarsKept++
			ext[r.Code] = []ds.StockExt{e}
			continue
		}
		prev, ok := prevs[r.Code]
		if !ok || prev.Close <= 0 || r.PrevClose <= 0 {
			rep.SkippedNoHistory++
			continue
		}
		ratio := prev.Close / r.PrevClose
		mult := 1.0
		switch {
		case math.Abs(ratio-1) <= multTolerance:
		case ratio > 1 && prev.Date == prevTD:
			mult = round6(ratio)
			rep.ExRights++
			if len(rep.ExRightsSample) < 10 {
				rep.ExRightsSample = append(rep.ExRightsSample, ExRightsHit{Code: r.Code, PrevDate: prev.Date, PrevClose: prev.Close, RefClose: r.PrevClose, Mult: mult})
			}
		default:
			rep.SkippedGap++
			continue
		}
		bars[r.Code] = []ds.StockBar{{Date: date, Close: r.Close, Mult: mult}}
		ext[r.Code] = []ds.StockExt{e}
		rep.BarsInserted++
	}
	rep.ExtSaved = len(ext)
	sort.Slice(rep.ExRightsSample, func(i, j int) bool { return rep.ExRightsSample[i].Code < rep.ExRightsSample[j].Code })
	if dryRun {
		return rep, nil
	}
	return rep, s.st.SaveStockPack(ctx, TDXPackSource, bars, ext)
}

func positiveMin(vals ...float64) float64 {
	out := 0.0
	for _, v := range vals {
		if v > 0 && (out == 0 || v < out) {
			out = v
		}
	}
	return out
}

func round6(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 6, 64), 64)
	return v
}
