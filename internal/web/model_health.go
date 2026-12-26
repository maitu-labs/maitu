package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

type modelHealthPeriod struct {
	Key             string  `json:"key"`
	Label           string  `json:"label"`
	From            string  `json:"from"`
	To              string  `json:"to"`
	Thermometer     float64 `json:"thermometer"`
	Layered         float64 `json:"layered"`
	Valuation       float64 `json:"valuation"`
	Hold            float64 `json:"hold"`
	MA200           float64 `json:"ma200"`
	ExcessValuation float64 `json:"excessValuation"`
	ExcessHold      float64 `json:"excessHold"`
	ExcessMA200     float64 `json:"excessMA200"`
	MaxDDDiff       float64 `json:"maxDDDiff"`
	SharpeDiff      float64 `json:"sharpeDiff"`
}

type modelHealthResponse struct {
	Status      string              `json:"status"` // green | yellow | red | insufficient
	Message     string              `json:"message"`
	GeneratedAt string              `json:"generatedAt"`
	Periods     []modelHealthPeriod `json:"periods"`
	// Sufficient=false 表示本地历史不够做模型体检（例如空库、核心历史还在初始化）；此时 Reason 说明缺什么，Periods 为空。
	Sufficient bool   `json:"sufficient"`
	Reason     string `json:"reason,omitempty"`
}

// modelHealthMinDays：模型体检至少需要这么多个交易日（约 1 年），否则“近 1 年”都算不出来。
const modelHealthMinDays = 250

func insufficientModelHealth(now time.Time, reason string) modelHealthResponse {
	return modelHealthResponse{Status: "insufficient", Message: reason, Reason: reason, GeneratedAt: now.Format(time.RFC3339),
		Periods: []modelHealthPeriod{}}
}

// modelHealthCache 是模型健康度结果的 24 小时缓存；generation 在参数变更时递增，丢弃过期的在途计算结果。
type modelHealthCache struct {
	mu         sync.Mutex
	value      modelHealthResponse
	at         time.Time
	key        string
	generation uint64
	group      singleflight.Group
}

func (s *Server) invalidateModelHealth() {
	s.modelHealthCache.mu.Lock()
	s.modelHealthCache.at = time.Time{}
	s.modelHealthCache.generation++
	s.modelHealthCache.mu.Unlock()
}

func (s *Server) modelHealth(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	p, err := s.store.ActiveParams(r.Context(), now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取生效参数失败")
		return
	}
	latest, _ := s.store.LastDate(r.Context(), ds.CNHS300Close)
	if latest == "" {
		// 空库或核心历史还没拉到：不是服务器错误，按“数据不足”返回 200（WP-9 遗留：此前返回 500）。
		writeJSON(w, http.StatusOK, insufficientModelHealth(now, "还没有沪深300 历史收盘价，模型体检要等核心指标同步完成后才能计算"))
		return
	}
	cacheKey := p.Version() + "|" + latest
	s.modelHealthCache.mu.Lock()
	if s.modelHealthCache.key == cacheKey && !s.modelHealthCache.at.IsZero() && now.Sub(s.modelHealthCache.at) < 24*time.Hour {
		cached := s.modelHealthCache.value
		s.modelHealthCache.mu.Unlock()
		writeJSON(w, http.StatusOK, cached)
		return
	}
	generation := s.modelHealthCache.generation
	s.modelHealthCache.mu.Unlock()
	// 多个窗口同时首开时共享计算。切页不会取消其他窗口的请求，参数失效后不再共用旧结果。
	result, err, _ := s.modelHealthCache.group.Do(fmt.Sprintf("%d|%s", generation, cacheKey), func() (any, error) {
		return s.computeModelHealth(context.WithoutCancel(r.Context()), now, p, cacheKey, generation)
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取模型回测数据失败")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) computeModelHealth(ctx context.Context, now time.Time, p engine.Params, cacheKey string, generation uint64) (modelHealthResponse, error) {
	history, _, err := job.Run(ctx, s.store, s.hub, market.CN, p)
	if err != nil {
		return modelHealthResponse{}, err
	}
	days := history.Days
	if len(days) < modelHealthMinDays {
		return insufficientModelHealth(now, fmt.Sprintf("本地只有 %d 个交易日的打分数据，模型体检至少需要 %d 个（约 1 年）", len(days), modelHealthMinDays)), nil
	}
	end := days[len(days)-1].Date
	cfg := backtest.DefaultConfig()
	cfg.From = days[0].Date
	cfg.To = end
	cfg.CostBps = 5
	cfg.ExecLag = 1
	cfg.Position = p.Position
	periods := []struct{ key, label, from string }{
		{"1y", "最近 1 年", cutoffDate(end, 1)}, {"3y", "最近 3 年", cutoffDate(end, 3)}, {"5y", "最近 5 年", cutoffDate(end, 5)}, {"all", "全样本", days[0].Date}, {"out", "样本外", cfg.Split},
	}
	result := modelHealthResponse{GeneratedAt: now.Format(time.RFC3339), Periods: make([]modelHealthPeriod, 0, len(periods)), Sufficient: true}
	for _, period := range periods {
		if period.from == "" || period.from > end {
			continue
		}
		local := cfg
		local.From = period.from
		run := backtest.Run(days, history.Events, local)
		row, ok := healthPeriod(period.key, period.label, run)
		if ok {
			result.Periods = append(result.Periods, row)
		}
	}
	result.Status, result.Message = healthStatus(result.Periods)
	if len(result.Periods) == 0 {
		result = insufficientModelHealth(now, "历史区间不足，暂时算不出任何一段回测")
	}
	s.modelHealthCache.mu.Lock()
	if s.modelHealthCache.generation == generation {
		s.modelHealthCache.value, s.modelHealthCache.at, s.modelHealthCache.key = result, now, cacheKey
	}
	s.modelHealthCache.mu.Unlock()
	return result, nil
}

func cutoffDate(end string, years int) string {
	d, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return end
	}
	return d.AddDate(-years, 0, 0).Format(time.DateOnly)
}

func healthPeriod(key, label string, result backtest.Result) (modelHealthPeriod, bool) {
	row := modelHealthPeriod{Key: key, Label: label, From: result.From, To: result.To}
	var layeredSharpe, valuationSharpe float64
	var layeredDD, valuationDD float64
	for _, strategy := range result.Strategies {
		switch strategy.Name {
		case "thermometer":
			row.Thermometer = strategy.TotalRet
		case "layered":
			row.Layered = strategy.TotalRet
			layeredDD, layeredSharpe = strategy.MaxDD, valueOrZero(strategy.Sharpe)
		case "valuation":
			row.Valuation = strategy.TotalRet
			valuationDD, valuationSharpe = strategy.MaxDD, valueOrZero(strategy.Sharpe)
		case "hold":
			row.Hold = strategy.TotalRet
			row.ExcessHold = row.Layered - strategy.TotalRet
		case "ma200":
			row.MA200 = strategy.TotalRet
			row.ExcessMA200 = row.Layered - strategy.TotalRet
		}
	}
	row.ExcessValuation = row.Layered - row.Valuation
	row.MaxDDDiff = layeredDD - valuationDD
	row.SharpeDiff = layeredSharpe - valuationSharpe
	return row, row.To != ""
}

func valueOrZero(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func healthStatus(periods []modelHealthPeriod) (string, string) {
	var recent, five, all, out *modelHealthPeriod
	for i := range periods {
		if periods[i].Key == "3y" {
			recent = &periods[i]
		}
		if periods[i].Key == "out" {
			out = &periods[i]
		}
		if periods[i].Key == "5y" {
			five = &periods[i]
		}
		if periods[i].Key == "all" {
			all = &periods[i]
		}
	}
	const tolerance = 0.01
	if recent != nil && out != nil && recent.ExcessValuation < -tolerance && out.ExcessValuation < -tolerance {
		return "red", fmtHealthMessage("近 3 年、样本外", recent.ExcessValuation, out.ExcessValuation)
	}
	if all != nil && five != nil && all.ExcessValuation < -0.20 && five.ExcessValuation < -tolerance {
		return "red", fmtHealthMessage("全样本、近 5 年", all.ExcessValuation, five.ExcessValuation)
	}
	var warnings []string
	for _, item := range []struct {
		label string
		row   *modelHealthPeriod
	}{{"近 3 年", recent}, {"近 5 年", five}, {"样本外", out}} {
		if item.row != nil && item.row.ExcessValuation < tolerance {
			warnings = append(warnings, fmt.Sprintf("%s %.1f%%", item.label, item.row.ExcessValuation*100))
		}
	}
	if recent != nil && recent.SharpeDiff < 0 {
		warnings = append(warnings, "近 3 年夏普")
	}
	if len(warnings) > 0 {
		return "yellow", "当前参数在" + strings.Join(warnings, "、") + "相对估值基线偏弱或持平"
	}
	return "green", "当前参数未发现相对估值基线的近期劣势"
}

func fmtHealthMessage(label string, values ...float64) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, fmt.Sprintf("%.1f 个百分点", value*100))
	}
	return "当前参数在" + label + "跑输估值基线（" + strings.Join(parts, "、") + "）"
}
