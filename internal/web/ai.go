package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

type briefSection = store.ResearchBriefSection

func decodeModelStrategyDraft(content string) (backtest.StrategyDraft, error) {
	var draft backtest.StrategyDraft
	start, end := strings.IndexByte(content, '{'), strings.LastIndexByte(content, '}')
	if start < 0 || end < start || strings.HasPrefix(content, "[") || json.Unmarshal([]byte(content[start:end+1]), &draft) != nil {
		return backtest.StrategyDraft{}, fmt.Errorf("模型未返回有效的策略 JSON 结构，请重试或改用本地规则解析")
	}
	return draft, backtest.ValidateStrategyDraft(draft)
}

func (s *Server) buildResearchBrief(ctx context.Context, tradeDate string) (string, []briefSection, error) {
	now := s.now().In(ds.Shanghai)
	date := ds.LatestFinalDate(now)
	if tradeDate != "" {
		date = tradeDate
	}
	active, err := s.store.ActiveParams(ctx, now)
	if err != nil {
		return "", nil, err
	}
	days, err := s.store.Scores(ctx, market.CN.ID, active.Version(), tradeDate, date)
	if err != nil {
		return "", nil, err
	}
	sections := []briefSection{{Title: "大盘温度"}, {Title: "宽基估值"}, {Title: "自选异动"}, {Title: "收盘策略信号"}, {Title: keyNewsSectionTitle}}
	if len(days) > 0 {
		last := days[len(days)-1]
		date = last.Date
		sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("沪深300 收盘 %.2f", last.Close))
		if !math.IsNaN(last.TS) {
			sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("择时温度 %.1f°", last.TS))
		}
		if !math.IsNaN(last.V) {
			sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("估值分位 %.1f%%", last.V))
		}
	}
	end, _ := time.Parse(time.DateOnly, date)
	for _, def := range radarIndices {
		rows := s.readRadarRows(ctx, def, end.AddDate(-10, 0, 0), end)
		row := summarizeRadar(def, rows, nil)
		if row.Error != "" {
			continue
		}
		line := fmt.Sprintf("%s %.2f（%s）", row.Name, row.Close, row.Date)
		if row.PE != nil {
			line += fmt.Sprintf(" · PE %.2f（%s）", *row.PE, row.PEDate)
		}
		sections[1].Lines = append(sections[1].Lines, line)
	}
	watches, err := s.store.StockWatched(ctx)
	if err != nil {
		return "", nil, err
	}
	type move struct {
		text string
		size float64
	}
	var moves []move
	for _, watch := range watches {
		change, ok := s.researchWatchMove(ctx, watch, date, end.AddDate(0, 0, -30).Format(time.DateOnly))
		if ok && math.Abs(change) >= .02 {
			moves = append(moves, move{fmt.Sprintf("%s %s %+.2f%%", watch.Code, watch.Name, change*100), math.Abs(change)})
		}
	}
	slices.SortStableFunc(moves, func(a, b move) int {
		if a.size > b.size {
			return -1
		}
		if a.size < b.size {
			return 1
		}
		return 0
	})
	for _, m := range moves[:min(6, len(moves))] {
		sections[2].Lines = append(sections[2].Lines, m.text)
	}
	items, err := s.store.ListCustomStrategies(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, item := range items {
		if item.WatchEnabled && item.LastSignalDate == date {
			sections[3].Lines = append(sections[3].Lines, item.Name+" · "+item.LastSignalSummary)
		}
	}
	newsLines, err := s.keyNewsLines(ctx, date, now)
	if err != nil {
		return "", nil, err
	}
	sections[4].Lines = newsLines
	for i, text := range []string{"该日暂无温度记录", "暂无可用本地估值快照", "已有行情的自选标的中暂无涨跌幅达到 2% 的记录", "暂无当日监控策略信号", "当日无重要新闻"} {
		if len(sections[i].Lines) == 0 {
			sections[i].Lines = []string{text}
		}
	}
	// P10-C2：「自选与持仓关注」轻量节只在有内容时追加（失败不影响简报主体）。
	if focus, err := s.watchFocusLines(ctx, date, now); err == nil && len(focus) > 0 {
		sections = append(sections, briefSection{Title: watchFocusSectionTitle, Lines: focus})
	}
	return date, sections, nil
}

func (s *Server) researchWatchMove(ctx context.Context, w store.StockWatch, date, after string) (float64, bool) {
	if w.Kind == store.SecOFund {
		navs, err := s.store.FundNAV(ctx, w.Code)
		if err != nil {
			return 0, false
		}
		var last, previous float64
		for _, nav := range navs {
			if nav.Date > date {
				break
			}
			previous, last = last, nav.AccNAV
			if nav.Date == date && previous > 0 && last > 0 {
				return last/previous - 1, true
			}
		}
		return 0, false
	}
	bars, err := s.store.StockBars(ctx, w.Code, after)
	if err != nil {
		return 0, false
	}
	for i, b := range bars {
		if b.Date == date && i > 0 && bars[i-1].Close > 0 && b.Mult > 0 {
			return b.Close*b.Mult/bars[i-1].Close - 1, true
		}
	}
	return 0, false
}
