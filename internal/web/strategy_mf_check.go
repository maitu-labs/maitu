package web

// v7-W5b：多因子体检（方案 8.3 W5b、v6 附录 C）。3 项：交易次数（有效调仓期数）、样本外、成本加倍，评级在
// backtest.CheckMultiFactor。多因子一次回测要读每一期的全市场截面（月频 2014 年起约 150 期，几十秒到几分钟），
// 所以体检不走同步的体检接口，而是随策略库卡片摘要在后台算：原方案那次回测同时给摘要和体检，体检只多跑一次成本加倍。
// 结果按 (key, specVersion, 数据日期) 写进 strategy_stat，卡片和编辑页的体检卡都读它；自动模拟按它拦（internal/job/sim_follow.go）。

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// multiFactorStatTimeout 是多因子摘要任务里每次回测的上限（原方案、成本加倍各一次），排队另计、同样长。
var multiFactorStatTimeout = 10 * time.Minute

// errMultiFactorCheckSync 是同步体检接口收到多因子时的说明。
var errMultiFactorCheckSync = errors.New("多因子体检要跑两次全市场回测（约几分钟），只对已保存的方案做：保存后随策略库卡片在后台计算，算完卡片和编辑页会显示")

// multiFactorStatAndCheck 跑原方案回测得到卡片摘要，再跑一次成本加倍，得到 3 项体检（落库用的 JSON）。
// 原方案或成本加倍失败时记录原因，体检留空。原方案排队太久没轮到时返回 job.ErrComputeBusy。
func (s *Server) multiFactorStatAndCheck(ctx context.Context, it *resolvedStrategy, version string) (registry.BacktestSummary, json.RawMessage, error) {
	if it.mf == nil {
		return registry.BacktestSummary{}, nil, errors.New("多因子方案不存在")
	}
	start := time.Now()
	spec := it.mf.Spec
	bctx, cancel := job.WithComputeLimits(ctx, multiFactorStatTimeout, multiFactorStatTimeout)
	base, err := s.runner.RunMultiFactorBacktest(bctx, spec)
	cancel()
	if err != nil {
		return registry.BacktestSummary{}, nil, err
	}
	summary := registry.FromMultiFactorResult(base, "")
	if !summary.Available {
		res, err := backtest.CheckMultiFactor(base, backtest.MultiFactorResult{}, false, "", checkOptionsFor(it))
		if err != nil {
			return summary, nil, err
		}
		return summary, s.checkStatJSON(res, summary.To, version), nil
	}
	baseMs := time.Since(start).Milliseconds()
	doubledSpec, capped := backtest.MultiFactorDoubledCost(spec)
	dctx, cancel := job.WithComputeLimits(ctx, multiFactorStatTimeout, multiFactorStatTimeout)
	doubled, err := s.runner.RunMultiFactorBacktest(dctx, doubledSpec)
	cancel()
	if errors.Is(err, store.ErrMarketFilling) {
		return summary, nil, err
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("web: multifactor check %s: 成本加倍回测失败：%v", it.env.Key, err)
		}
		summary.CheckError = "上次成本加倍回测失败：" + err.Error()
		if errors.Is(err, job.ErrComputeBusy) {
			summary.CheckError = "成本加倍回测排队超时"
		} else if errors.Is(err, context.DeadlineExceeded) {
			summary.CheckError = "上次成本加倍回测超时"
		}
		return summary, nil, nil
	}
	res, err := backtest.CheckMultiFactor(base, doubled, capped, "", checkOptionsFor(it))
	if err != nil {
		summary.CheckError = "上次无法比较原方案与成本加倍的回测"
		log.Printf("web: multifactor check %s: %v", it.env.Key, err)
		return summary, nil, nil
	}
	log.Printf("web: multifactor check %s: %s，原方案回测 %d ms，体检共 %d ms", it.env.Key, res.Status, baseMs, time.Since(start).Milliseconds())
	return summary, s.checkStatJSON(res, summary.To, version), nil
}

type checkUnavailable string

func (e checkUnavailable) Error() string { return string(e) }

// savedMultiFactorCheck 给同步体检接口用：返回库里这条多因子方案当前版本、当前数据日期的体检结果；
// 没有（还没算或数据日期变了）时排进后台队列并返回 ok=false。
func (s *Server) savedMultiFactorCheck(ctx context.Context, it *resolvedStrategy) (backtest.CheckResult, bool, error) {
	date, err := s.attachStrategyStats(ctx, []*resolvedStrategy{it}, false)
	if err != nil {
		return backtest.CheckResult{}, false, err
	}
	var stored struct {
		backtest.CheckResult
		DataTo string `json:"dataTo"`
	}
	state, _ := s.multiFactorCheckState(it)
	if state == "done" && it.env.Backtest != nil && json.Unmarshal(it.env.Check, &stored) == nil && stored.DataTo == it.env.Backtest.DataTo {
		switch stored.Status {
		case job.CheckPass, job.CheckCaution, job.CheckFail, job.CheckUnsupported:
			return stored.CheckResult, true, nil
		}
	}
	if it.benchmarkGap != "" {
		return backtest.CheckResult{}, false, checkUnavailable(it.benchmarkGap)
	}
	j := strategyStatJob{key: it.env.Key, specVersion: it.env.SpecVersion, dataDate: date, kind: it.env.Kind, auto: it.autoBound(), wake: true}
	if !s.enqueueStrategyStats([]strategyStatJob{j}) {
		return backtest.CheckResult{}, false, checkUnavailable("体检队列已满或服务正在关闭，请稍后重新体检")
	}
	return backtest.CheckResult{}, false, nil
}

// 查询不入队。等待重试也算已排队，显式请求可以提前唤醒。
func (s *Server) multiFactorCheckState(it *resolvedStrategy) (string, string) {
	id := (strategyStatJob{key: it.env.Key, specVersion: it.env.SpecVersion, kind: it.env.Kind}).id()
	q := s.strategyStatQueue()
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.current == id:
		return "running", "正在体检"
	case q.queued[id]:
		return "queued", "体检已排队"
	case q.failed[id].reason != "":
		return "failed", q.failed[id].reason
	case it.benchmarkGap != "":
		return "failed", it.benchmarkGap
	case it.env.Backtest != nil && it.env.Backtest.CheckError != "":
		return "failed", it.env.Backtest.CheckError
	case !it.env.Pending && len(it.env.Check) > 0:
		return "done", ""
	default:
		return "failed", "未取得体检结果，请重新体检"
	}
}
