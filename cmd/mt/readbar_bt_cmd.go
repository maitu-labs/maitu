package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"math/rand"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// cmdReadbarBacktest 在本地全部 A 股日线上回测五因子“设置”（分数上穿阈值且行情不是下降趋势 / 高波动），
// 输出 JSON 与中文 Markdown 报告。只读数据库；DuckDB 同一文件不能两个进程同时写，请对数据副本或停服后运行。
//
// -market us（方案 U3，docs/ux-review/2026-12-18-us-readbar.md）：股票池由 -symbols 给出（标普500 + 纳指100 当前成分），
// 日线来自 intl_bar（mt us-backfill 回补），按拆股前复权；零佣金、双边滑点、卖出监管费（-sell-fee）；当天可卖；
// 基准 SPY 与 QQQ；达标标准另加“跑赢基准”。疑似漏了拆股记录的整只剔除并在报告里列出。
func cmdReadbarBacktest(args []string) error {
	fs := flag.NewFlagSet("readbar-backtest", flag.ExitOnError)
	out := fs.String("out", "readbar-backtest.json", "JSON 报告输出路径")
	md := fs.String("md", "", "Markdown 报告输出路径（留空只打印到标准输出）")
	thresholds := fs.String("thresholds", "65,70,75", "阈值列表（小范围稳健性检查），主方案取 70")
	exits := fs.String("exits", "split,t1,t2", "离场方式列表：split（一半目标 1、其余目标 2）、t1、t2")
	maxHold := fs.Int("maxhold", 20, "最多持有根数，到期收盘离场")
	randomP := fs.Float64("random-p", 0.02, "随机入场基线的抽样概率")
	skipOpen := fs.Bool("skip-open", false, "同一只股票上一笔没离场时忽略新的设置（默认每次上穿都算，与看盘页口径一致）")
	workers := fs.Int("workers", runtime.NumCPU(), "并发股票数")
	limit := fs.Int("limit", 0, "只跑前 N 只（调试用，0 为全部）")
	mkt := fs.String("market", "cn", "市场：cn（A 股，全部本地日线）| us（美股，股票池见 -symbols）")
	symbolsPath := fs.String("symbols", "", "美股股票池文件（每行一个代码，# 开头为注释）；-market us 时必填")
	to := fs.String("to", "", "美股只用这天（含，美东当地日期）及以前的日线；留空不限")
	slippage := fs.Float64("slippage", 0, "单边滑点（0 用默认：万 5）")
	sellFee := fs.Float64("sell-fee", 0.00003, "美股卖出监管费率（SEC 第 31 条费 + FINRA TAF，按卖出金额；默认 0.3 个基点，偏保守）")
	stressSlip := fs.Float64("stress-slippage", 0, "成本加压：用这个单边滑点再跑一次主方案（只作描述，0 不跑）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// 读盘回测要用多年日线：全市场更早的历史还没补完时，本地每只只有一年多，回测出来的统计不能当结论。
	if pending, deep, total := a.runner.HistoryPending(ctx); pending {
		return fmt.Errorf("全市场更早的历史日线还在补（%d / %d 只已补全），补完后再回测", deep, total)
	}

	var ths []int
	for _, s := range strings.Split(*thresholds, ",") {
		if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 && v <= 100 {
			ths = append(ths, v)
		}
	}
	if len(ths) == 0 {
		return errors.New("阈值列表为空")
	}
	var exitList []string
	for _, s := range strings.Split(*exits, ",") {
		switch s = strings.TrimSpace(s); s {
		case backtest.SetupExitSplit, backtest.SetupExitT1, backtest.SetupExitT2:
			exitList = append(exitList, s)
		}
	}
	if len(exitList) == 0 {
		return errors.New("离场方式列表为空")
	}

	us := strings.EqualFold(*mkt, "us")
	if !us && !strings.EqualFold(*mkt, "cn") {
		return errors.New("-market 只能是 cn 或 us")
	}
	var codes []string
	var load func(code string) ([]readbar.Bar, error)
	base := backtest.SetupOptions{MaxHold: *maxHold, RandomP: *randomP, SkipWhileOpen: *skipOpen, Slippage: *slippage}
	if us {
		if *symbolsPath == "" {
			return errors.New("-market us 需要 -symbols 股票池文件")
		}
		if codes, err = readSymbolList(*symbolsPath); err != nil {
			return err
		}
		load = func(code string) ([]readbar.Bar, error) { return job.USReadbarBars(ctx, a.store, code, *to) }
		fee := *sellFee
		base.Commission, base.SameDayExit = -1, true
		base.SellTax = func(string) float64 { return fee }
	} else {
		list, err := a.store.StockList(ctx)
		if err != nil {
			return err
		}
		var secs []store.Security
		for _, x := range list {
			if x.Kind == store.SecStock && x.LastDate != "" {
				codes = append(codes, x.Code)
				secs = append(secs, store.Security{Kind: store.SecStock, Code: x.Code})
			}
		}
		names, _ := a.store.SecurityNames(ctx, secs)
		load = func(code string) ([]readbar.Bar, error) {
			return loadBacktestBars(ctx, a.store, code, names[store.SecStock+":"+code])
		}
	}
	if *limit > 0 && len(codes) > *limit {
		codes = codes[:*limit]
	}

	type key struct {
		th   int
		exit string
	}
	var mu sync.Mutex
	variants := map[key]*backtest.SetupVariant{}
	for _, e := range exitList {
		for _, th := range ths {
			variants[key{th, e}] = &backtest.SetupVariant{Threshold: th, Exit: e}
		}
	}
	first, last := "", ""
	done, failed, used := 0, 0, 0
	var excluded []string // 美股：没有计入的证券与原因
	var stress []backtest.SetupTrade
	start := time.Now()
	jobs := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < max(1, *workers); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for code := range jobs {
				bars, err := load(code)
				var why string
				switch {
				case err != nil:
					why = "读取失败：" + err.Error()
				case len(bars) == 0:
					why = "本地没有日线（没拉到）"
				case len(bars) < 260:
					why = fmt.Sprintf("日线只有 %d 根（不足 260 根）", len(bars))
				case us:
					if sus := backtest.SuspectSplits(bars); len(sus) > 0 {
						why = "疑似漏了拆股记录：" + strings.Join(sus, "、")
					}
				}
				if why != "" {
					mu.Lock()
					done++
					if err != nil {
						failed++
					}
					if us {
						excluded = append(excluded, code+"："+why)
					}
					mu.Unlock()
					continue
				}
				pts := readbar.Series(bars, readbar.Options{})
				h := fnv.New64a()
				_, _ = h.Write([]byte(code))
				seed := int64(h.Sum64())
				local := map[key]backtest.SetupSimResult{}
				for _, e := range exitList {
					// 同一离场方式下各阈值共用一次模拟；随机基线每个离场方式用同一个种子，抽到的日子相同。
					o := base
					o.Thresholds, o.Exit = ths, e
					res := backtest.SimulateSetups(code, bars, pts, o, rand.New(rand.NewSource(seed)))
					for _, th := range ths {
						local[key{th, e}] = res
					}
				}
				var localStress []backtest.SetupTrade
				if *stressSlip > 0 {
					o := base
					o.Thresholds, o.Exit, o.Slippage, o.RandomP = []int{70}, backtest.SetupExitSplit, *stressSlip, -1
					localStress = backtest.SimulateSetups(code, bars, pts, o, nil).Trades
				}
				mu.Lock()
				stress = append(stress, localStress...)
				for k, res := range local {
					v := variants[k]
					for _, t := range res.Trades {
						if t.Threshold == k.th {
							v.Trades = append(v.Trades, t)
						}
					}
					v.Random = append(v.Random, res.Random...)
					v.Blocked += res.LimitBlocked[k.th]
				}
				for _, res := range local {
					if res.FirstDate != "" && (first == "" || res.FirstDate < first) {
						first = res.FirstDate
					}
					if res.LastDate > last {
						last = res.LastDate
					}
					break
				}
				done++
				used++
				if done%500 == 0 {
					fmt.Fprintf(os.Stderr, "已完成 %d / %d 只，用时 %v\n", done, len(codes), time.Since(start).Round(time.Second))
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, c := range codes {
		select {
		case jobs <- c:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	cfg := backtest.SetupReportConfig{Market: "CN"}
	if us {
		cfg = backtest.SetupReportConfig{Market: "US", RequireBench: true,
			Universe: "美股（标普500 + 纳指100 当前成分，日线不少于 260 根；只含当前成分，有幸存者偏差）"}
		for _, sym := range []string{"SPY", "QQQ"} {
			bars, err := job.USReadbarBars(ctx, a.store, sym, *to)
			if err != nil || len(bars) == 0 {
				fmt.Fprintf(os.Stderr, "没有读到 %s 日线，这个基准为空\n", sym)
			}
			b := backtest.SetupBench{Name: sym}
			for _, x := range bars {
				b.Dates, b.Closes = append(b.Dates, x.Date), append(b.Closes, x.Close)
			}
			cfg.Benches = append(cfg.Benches, b)
		}
	} else {
		cfg.Benches = []backtest.SetupBench{loadHS300Bench(ctx, a, first, last)}
	}
	list2 := make([]backtest.SetupVariant, 0, len(variants))
	for _, e := range exitList {
		for _, th := range ths {
			list2 = append(list2, *variants[key{th, e}])
		}
	}
	main := backtest.SetupVariantID{Threshold: 70, Exit: backtest.SetupExitSplit}
	report := backtest.BuildSetupReport(list2, main, used, first, last, cfg, time.Now())
	report.SkipWhileOpen = *skipOpen
	if *stressSlip > 0 {
		report.AddStress(fmt.Sprintf("阈值 70、split，单边滑点 %.1f 个基点", *stressSlip*1e4), stress)
	}
	sort.Strings(excluded)
	report.Excluded = excluded
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		return err
	}
	text := report.Markdown()
	if *md != "" {
		if err := os.WriteFile(*md, []byte(text), 0o644); err != nil {
			return err
		}
	}
	fmt.Println(text)
	fmt.Fprintf(os.Stderr, "完成 %d 只（读取失败 %d），用时 %v；JSON：%s\n", done, failed, time.Since(start).Round(time.Second), *out)
	return nil
}

// loadHS300Bench 读沪深 300 收盘：与信号战绩同源（温度计指标库，按数据源路由），没有时退回本地指数日线。
func loadHS300Bench(ctx context.Context, a *app, first, last string) backtest.SetupBench {
	var dates []string
	var closes []float64
	if cov, err := a.store.Coverage(ctx); err == nil {
		var route []string
		if a.hub != nil {
			route = a.hub.Snapshot().Route(ds.CNHS300Close)
		}
		if pts, _, err := job.LoadMetricRange(ctx, a.store, ds.CNHS300Close, route, cov, first, last); err == nil {
			for _, p := range pts {
				if p.Value > 0 {
					dates, closes = append(dates, p.Date), append(closes, p.Value)
				}
			}
		}
	}
	if len(dates) == 0 {
		if idx, _, err := a.store.IndexBars(ctx, "000300", first, last); err == nil {
			for _, b := range idx {
				if b.Close > 0 {
					dates, closes = append(dates, b.Date), append(closes, b.Close)
				}
			}
		}
	}
	if len(dates) == 0 {
		fmt.Fprintln(os.Stderr, "没有读到沪深 300 收盘，基准对照为空")
	}
	return backtest.SetupBench{Name: "沪深300", Dates: dates, Closes: closes}
}

// loadBacktestBars 与看盘页读盘同一口径：stock_bar 收盘与除权乘数 + stock_daily_ext 开高低与成交量，前复权，按板块涨跌幅标涨跌停。
func loadBacktestBars(ctx context.Context, st *store.Store, code, name string) ([]readbar.Bar, error) {
	bars, err := st.StockBars(ctx, code, "")
	if err != nil {
		return nil, err
	}
	extRows, err := st.StockExt(ctx, code)
	if err != nil {
		return nil, err
	}
	byDate := make(map[string]ds.StockExt, len(extRows))
	for _, e := range extRows {
		byDate[e.Date] = e
	}
	days := make([]readbar.RawDay, 0, len(bars))
	for _, b := range bars {
		if !(b.Close > 0) {
			continue
		}
		d := readbar.RawDay{Date: b.Date, Close: b.Close, Mult: b.Mult}
		if e, ok := byDate[b.Date]; ok && e.High > 0 {
			d.Open, d.High, d.Low, d.Volume = e.Open, e.High, e.Low, e.Volume
		}
		days = append(days, d)
	}
	return readbar.AdjustWith(days, func(date string) float64 { return sim.PriceLimitRateOn(code, name, date) }, 2), nil
}
