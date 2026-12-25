package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/pmeval"
)

func cmdPM(args []string) error {
	a, err := setup(flag.NewFlagSet("polymarket", flag.ExitOnError), args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if !a.pm.Configured() {
		return errors.New("未安装或未启用 Polymarket 插件，请在 Web「插件与模块」页面一键安装")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = a.pm.SyncOnce(ctx)
	for _, line := range a.pm.Status().Log {
		fmt.Println(line)
	}
	return err
}

func cmdPMBook(args []string) error {
	fs := flag.NewFlagSet("pmbook", flag.ExitOnError)
	d := fs.Duration("d", time.Minute, "运行时长")
	syncMarkets := fs.Bool("sync", false, "采集期间同步市场与结算结果，每分钟报告采集计数")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if !a.pmBook.Configured() {
		return errors.New("尚未启用 Polymarket 盘口采集，请在 Web「Polymarket」页面设置采集间隔")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *d)
	defer cancel()
	if *syncMarkets {
		var workers sync.WaitGroup
		workers.Go(func() { a.pm.RunMetadata(ctx) })
		workers.Go(func() { logPMBookProgress(ctx, a.pmBook, a.pm) })
		defer func() {
			cancel()
			workers.Wait()
		}()
	}
	a.pmBook.Run(ctx)
	s := a.pmBook.Status()
	for _, t := range s.Targets {
		fmt.Printf("%s  %s  %s → %s\n", t.Series, t.Slug, t.Start.Local().Format("15:04"), t.End.Local().Format("15:04"))
	}
	fmt.Printf("采集 %d 轮，写入盘口快照 %d 条、现货价 %d 条", s.Ticks, s.Books, s.Spots)
	if s.LastErr != "" {
		fmt.Printf("；最近错误（%s）：%s", s.ErrAt.Local().Format("15:04:05"), s.LastErr)
	}
	fmt.Println()
	return nil
}

func logPMBookProgress(ctx context.Context, collector *job.PMBookCollector, markets *job.PMSyncer) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s := collector.Status()
			m := markets.Status()
			log.Printf("盘口采集进度：目标 %d，成功 %d 轮，盘口 %d 条，现货 %d 条，连续采集错误 %d，最近市场同步错误 %d",
				len(s.Targets), s.Ticks, s.Books, s.Spots, s.Errors, m.Errors)
		}
	}
}

func cmdPMEval(args []string) error {
	fs := flag.NewFlagSet("pmeval", flag.ExitOnError)
	days := fs.Int("days", 14, "评估最近多少天（0 为全部）")
	from := fs.String("from", "", "起始时间（含，RFC3339，优先于 -days）")
	to := fs.String("to", "", "截止时间（不含，RFC3339）")
	coverage := fs.Bool("coverage", false, "检查样本区间的盘口与现货覆盖，须指定 -to")
	delayMs := fs.Int64("delay", 1000, "模拟下单延迟（毫秒）")
	minEdge := fs.Float64("min-edge", 0.03, "最小预期收益过滤")
	ksrc := fs.String("ksrc", "", "起始价来源过滤（exact/spot/bar，空为全部）")
	sizing := fs.String("sizing", "fixed", "仓位模式（fixed/kelly）")
	mode := fs.String("mode", "taker", "执行模式（taker=主动吃单 / maker=被动挂单0费）")
	askMin := fs.Float64("ask-min", 0, "卖一价格下限（0-1）")
	askMax := fs.Float64("ask-max", 0, "卖一价格上限（0-1，0为不限）")
	usd := fs.Float64("usd", 20, "单笔金额或凯利上限（USDC）")
	all := fs.Bool("all", false, "不过滤每市场重复信号（默认每市场只取第一条）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	cfg := pmeval.DefaultConfig()
	cfg.DelayMs, cfg.MinEdge, cfg.KSrc, cfg.Sizing, cfg.ExecMode, cfg.AskMin, cfg.AskMax, cfg.OrderUSD, cfg.FirstPerMarket =
		*delayMs, *minEdge, *ksrc, *sizing, *mode, *askMin, *askMax, *usd, !*all
	fromMs, toMs, err := pmEvalBounds(*from, *to, *days, time.Now())
	if err != nil {
		return err
	}
	if *from != "" || *to != "" {
		start, end := "最早记录", "最新记录"
		if fromMs != 0 {
			start = time.UnixMilli(fromMs).UTC().Format(time.RFC3339Nano)
		}
		if toMs != 0 {
			end = time.UnixMilli(toMs + 1).UTC().Format(time.RFC3339Nano)
		}
		fmt.Printf("样本区间 [%s, %s)\n", start, end)
	}
	if *coverage {
		return printPMEvalCoverage(a, fromMs, toMs)
	}
	rep, err := job.EvaluatePMSignals(context.Background(), a.store, fromMs, toMs, cfg)
	if err != nil {
		return err
	}
	fmt.Printf("信号：原始 %d → 过滤/去重 %d（%d 个市场，%d 个 %dm 聚类）\n",
		rep.RawSignals, rep.FilteredSignals, rep.UniqueMarkets, rep.Clusters, cfg.ClusterMin)
	fmt.Printf("总计：已结算 %d，胜率 %.1f%%（模型均价 %.1f%%），Brier=%.4f，均卖一 %.1f¢，理论1股累计 %+.2f\n",
		rep.Overall.Resolved, rep.Overall.WinRate*100, rep.Overall.AvgModelP*100, rep.Overall.Brier, rep.Overall.AvgAsk*100, rep.Overall.TheoreticalPnL)
	fmt.Println("--- 按起始价来源 ---")
	for _, b := range rep.ByKSrc {
		fmt.Printf("  %-6s  N=%-4d 已结算=%-4d 胜率=%5.1f%% 模型=%5.1f%% Brier=%.4f 理论1股=%+.2f\n",
			b.Key, b.N, b.Resolved, b.WinRate*100, b.AvgModelP*100, b.Brier, b.TheoreticalPnL)
	}
	fmt.Println("--- 按剩余时间 ---")
	for _, b := range rep.ByTau {
		fmt.Printf("  %-8s N=%-4d 已结算=%-4d 胜率=%5.1f%% 模型=%5.1f%% Brier=%.4f 理论1股=%+.2f\n",
			b.Key, b.N, b.Resolved, b.WinRate*100, b.AvgModelP*100, b.Brier, b.TheoreticalPnL)
	}
	fmt.Println("--- 按 Edge 区间 ---")
	for _, b := range rep.ByEdge {
		fmt.Printf("  %-8s N=%-4d 已结算=%-4d 胜率=%5.1f%% 模型=%5.1f%% Brier=%.4f 理论1股=%+.2f\n",
			b.Key, b.N, b.Resolved, b.WinRate*100, b.AvgModelP*100, b.Brier, b.TheoreticalPnL)
	}
	fmt.Println("--- 按卖一价格区间 ---")
	for _, b := range rep.ByAsk {
		fmt.Printf("  %-8s N=%-4d 已结算=%-4d 胜率=%5.1f%% 模型=%5.1f%% Brier=%.4f 理论1股=%+.2f\n",
			b.Key, b.N, b.Resolved, b.WinRate*100, b.AvgModelP*100, b.Brier, b.TheoreticalPnL)
	}
	r := rep.Replay
	fmt.Printf("--- 盘口回放（%s，延迟 %dms，%s $%.0f）---\n", cfg.ExecMode, cfg.DelayMs, cfg.Sizing, cfg.OrderUSD)
	if r.Pending > 0 {
		fmt.Printf("  待结算 %d 笔，成本 $%.2f 计入权益，业绩只统计已结算成交\n", r.Pending, r.PendingCost)
	}
	fmt.Printf("  已结算成交 %d 笔（胜 %d / 负 %d，胜率 %.1f%%），跳过：心跳超时 %d / 无盘口 %d / 风控 %d / 无法成交 %d\n",
		r.Executed, r.Wins, r.Losses, r.WinRate*100, r.SkippedStale, r.SkippedNoBook, r.SkippedRisk, r.SkippedNoFill)
	fmt.Printf("  净盈亏 %+.2f（期末权益 $%.2f），成交额 $%.2f，手续费 $%.2f，ROI %+.2f%%，最大回撤 %.2f%%，均滑点 %+.2f¢，聚类夏普 %.2f\n",
		r.NetPnL, r.FinalEquity, r.TotalGross, r.TotalFees, r.ROIOnVolume*100, r.MaxDD*100, r.AvgSlippage*100, r.ClusterSharpe)
	fmt.Printf("  成交时间聚类 %d 个，正收益聚类 %.1f%%\n", r.Clusters, r.ClusterWinRate*100)
	for _, section := range []struct {
		title   string
		buckets []pmeval.ReplayBucket
	}{{"Edge", r.ByEdge}, {"信号卖一", r.ByAsk}, {"信号 UTC 日期", r.ByDay}} {
		fmt.Printf("--- 回放净盈亏按%s分组 ---\n", section.title)
		for _, b := range section.buckets {
			fmt.Printf("  %-8s 成交 %d 笔，净盈亏 %+.2f\n", b.Key, b.Executed, b.NetPnL)
		}
	}
	return nil
}

func printPMEvalCoverage(a *app, fromMs, toMs int64) error {
	if toMs == 0 {
		return errors.New("覆盖核验须用 -to 指定截止时间")
	}
	series := a.cfg.Polymarket.Book.Series
	if len(series) == 0 {
		series = a.pm.Series()
	}
	if len(series) == 0 {
		return errors.New("覆盖核验须在配置中指定采集系列")
	}
	endMs := toMs + 1
	reports, err := job.PMEvalCoverage(context.Background(), a.store, series, fromMs, endMs)
	if err != nil {
		return err
	}
	span := float64(endMs - fromMs)
	for _, r := range reports {
		fmt.Printf("%s：已知市场 %d，已结算 %d，有双边盘口 %d，已知盘期占区间 %.2f%%，有双边盘口的盘期占区间 %.2f%%\n",
			r.Series, r.Markets, r.Resolved, r.WithBook, 100*float64(r.MarketMillis)/span, 100*float64(r.BookMillis)/span)
		if r.Markets > 0 {
			fmt.Printf("  双边盘口快照 %d 条，含盘期两端的最大盘内快照缺口 %s\n",
				r.BookSnapshots, time.Duration(r.BookMaxGapMs)*time.Millisecond)
		}
		fmt.Printf("  %s：现货样本 %d，心跳 P99 %dms，>10s 缺口 %d 次，含区间两端的最大缺口 %s\n",
			r.Spot.Symbol, r.Spot.Samples, r.Spot.P99Ms, r.Spot.GapsOver10s, time.Duration(r.SpotWindowGapMs)*time.Millisecond)
	}
	return nil
}

func pmEvalBounds(from, to string, days int, now time.Time) (int64, int64, error) {
	var fromMs, toMs int64
	anchor := now
	if to != "" {
		end, err := time.Parse(time.RFC3339, to)
		if err != nil || end.UnixMilli() <= 1 {
			return 0, 0, errors.New("-to 须为有效的 RFC3339 时间")
		}
		anchor = end
		toMs = pmEvalTimestamp(end) - 1 // 存储层采用包含截止毫秒的查询。
	}
	if from != "" {
		start, err := time.Parse(time.RFC3339, from)
		if err != nil || start.UnixMilli() <= 0 {
			return 0, 0, errors.New("-from 须为有效的 RFC3339 时间")
		}
		fromMs = pmEvalTimestamp(start)
	} else if days > 0 {
		fromMs = anchor.AddDate(0, 0, -days).UnixMilli()
	}
	if toMs != 0 && fromMs > toMs {
		return 0, 0, errors.New("-from 须早于 -to")
	}
	return fromMs, toMs, nil
}

func pmEvalTimestamp(at time.Time) int64 {
	ms := at.UnixMilli()
	if time.UnixMilli(ms).Before(at) {
		ms++
	}
	return ms
}
