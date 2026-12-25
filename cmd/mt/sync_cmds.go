package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/importer"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

func cmdSync(args []string) error {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	full := fs.Bool("full", false, "从回填起点全量回填")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	job.RegisterFactorRankSync(a.runner, a.store)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	st, err := a.runner.RunSync(ctx, *full)
	if err != nil {
		return err
	}
	for _, line := range st.Log {
		fmt.Println(line)
	}
	if st.State != "done" {
		return fmt.Errorf("同步结束状态：%s", st.State)
	}
	return nil
}

func cmdBreadth(args []string) error {
	fs := flag.NewFlagSet("breadth", flag.ExitOnError)
	full := fs.Bool("full", false, "清空后从头回填")
	local := fs.Bool("local", false, "不同步个股日线，只从本地数据重算派生指标（市场广度）")
	refetch := fs.String("refetch", "", "逗号分隔的证券代码：这次同步把它们的日线从头取一遍（补回早期缺失的历史）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if codes := splitCodes(*refetch); len(codes) > 0 {
		if *local {
			return errors.New("-refetch 要向数据源取数，不能和 -local 一起用")
		}
		marked, err := a.store.MarkHistoryShallow(ctx, codes)
		if err != nil {
			return err
		}
		report, n := refetchReport(codes, marked)
		fmt.Print(report)
		if n == 0 {
			return errors.New("没有一只证券可以从头取，没有开始同步")
		}
	}
	done := make(chan struct{})
	go func() {
		printed := 0
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if st := a.runner.Current(); st != nil {
					for ; printed < len(st.Log); printed++ {
						fmt.Println(st.Log[printed])
					}
				}
			}
		}
	}()
	run := func() (*job.Status, error) { return a.runner.RunBreadth(ctx, *full) }
	if *local {
		run = func() (*job.Status, error) { return a.runner.RunDerivedLocal(ctx) }
	}
	st, err := run()
	close(done)
	if err != nil {
		return err
	}
	time.Sleep(10 * time.Millisecond)
	for _, line := range st.Log[max(0, len(st.Log)-3):] {
		fmt.Println(line)
	}
	if st.State != "done" {
		return fmt.Errorf("结束状态：%s", st.State)
	}
	return nil
}

// refetchReport 逐只写明 -refetch 的结果，返回文字与标上的只数。
func refetchReport(codes []string, marked map[string]bool) (string, int) {
	var sb strings.Builder
	n := 0
	for _, code := range codes {
		if marked[code] {
			n++
			fmt.Fprintf(&sb, "%s：已标记，这次同步从头取日线\n", code)
		} else {
			fmt.Fprintf(&sb, "%s：没有标记（不在证券清单里、本地还没有日线，或已退市）\n", code)
		}
	}
	return sb.String(), n
}

// splitCodes 把逗号分隔的代码拆开，去掉空白与空项。
func splitCodes(s string) []string {
	var out []string
	for code := range strings.SplitSeq(s, ",") {
		if code = strings.TrimSpace(code); code != "" {
			out = append(out, code)
		}
	}
	return out
}

func cmdImportBars(args []string) error {
	fs := flag.NewFlagSet("import-bars", flag.ExitOnError)
	source := fs.String("source", "import", "写入 stock_bar.source 的来源名")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if fs.NArg() != 1 {
		return errors.New("用法：mt import-bars [-source 名称] 文件.csv（列：code,date,close[,mult]）")
	}
	f, err := os.Open(fs.Arg(0))
	if err != nil {
		return err
	}
	defer f.Close()
	bars, err := importer.ParseBars(f)
	if err != nil {
		return err
	}
	res, err := importer.ImportBars(context.Background(), a.store, bars, *source, time.Now())
	if err != nil {
		return err
	}
	fmt.Println(fmt.Sprintf("已导入 %d 只证券、%d 根日线（来源 %s）。", res.Codes, res.Rows, *source),
		"含股票时运行 mt breadth -local 重算市场广度。")
	return nil
}

// cmdOHLCBackfill 补齐只有收盘价、没有开高低与成交量的日线（与数据健康页“补齐开高低”同一任务）。
// 需要独占数据库：服务在运行时请改用数据健康页或 POST /api/jobs/ohlc-backfill。
func cmdOHLCBackfill(args []string) error {
	fs := flag.NewFlagSet("ohlc-backfill", flag.ExitOnError)
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	done := make(chan struct{})
	go printJobLog(a, done)
	st, err := a.runner.RunOHLCBackfill(ctx)
	close(done)
	if err != nil {
		return err
	}
	for _, line := range st.Log[max(0, len(st.Log)-2):] {
		fmt.Println(line)
	}
	if st.State != "done" {
		return fmt.Errorf("结束状态：%s", st.State)
	}
	return nil
}

// printJobLog 每秒把当前任务的新日志打印到标准输出，直到 done 关闭。
func printJobLog(a *app, done <-chan struct{}) {
	printed := 0
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if st := a.runner.Current(); st != nil {
				for ; printed < len(st.Log); printed++ {
					fmt.Println(st.Log[printed])
				}
			}
		}
	}
}

func cmdExtBackfill(args []string) error {
	fs := flag.NewFlagSet("ext-backfill", flag.ExitOnError)
	from := fs.String("from", job.ExtBackfillFrom, "回填起点")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if _, err := time.Parse("2006-01-02", *from); err != nil {
		return fmt.Errorf("-from 格式应为 YYYY-MM-DD")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	done := make(chan struct{})
	go func() {
		printed := 0
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if st := a.runner.Current(); st != nil {
					for ; printed < len(st.Log); printed++ {
						fmt.Println(st.Log[printed])
					}
				}
			}
		}
	}()
	st, err := a.runner.RunExtBackfill(ctx, *from)
	close(done)
	if err != nil {
		return err
	}
	for _, line := range st.Log[max(0, len(st.Log)-2):] {
		fmt.Println(line)
	}
	if st.State != "done" {
		return fmt.Errorf("结束状态：%s", st.State)
	}
	return nil
}

func cmdGapFill(args []string) error {
	fs := flag.NewFlagSet("gapfill", flag.ExitOnError)
	source := fs.String("source", "tencent", "用于补缺口的个股数据源插件名")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if _, err := a.runner.StartGapFill(*source, fs.Args()); err != nil {
		return err
	}
	printed := 0
	for {
		time.Sleep(time.Second)
		st := a.runner.Current()
		for ; printed < len(st.Log); printed++ {
			fmt.Println(st.Log[printed])
		}
		if st.State != "running" {
			if st.State != "done" {
				return fmt.Errorf("结束状态：%s", st.State)
			}
			return nil
		}
	}
}

func cmdScore(args []string) error {
	a, err := setup(flag.NewFlagSet("score", flag.ExitOnError), args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	start := time.Now()
	res, err := job.Score(context.Background(), a.store, a.hub, market.CN, time.Now())
	if err != nil {
		return err
	}
	d := res.Last
	fmt.Printf("参数 %s，%d 个交易日，耗时 %v；数据源 %v\n", res.Version, res.Days, time.Since(start).Round(time.Millisecond), res.Sources)
	fmt.Printf("最新 %s：收盘 %.2f  V=%.1f(%s)  T1=%.1f T2=%.1f T4=%.1f  T_base=%.1f T_pct=%.1f T_s=%.1f  降级=%v\n",
		d.Date, d.Close, d.V, d.Tier, d.T[0], d.T[1], d.T[3], d.TBase, d.TPct, d.TS, d.Degraded)
	return nil
}

// cmdValuation 补齐个股估值（V-D）：通达信股本与专业财务数据 × 本地日线推算总市值、流通市值、PE(TTM)、PB。
func cmdValuation(args []string) error {
	fs := flag.NewFlagSet("valuation", flag.ExitOnError)
	full := fs.Bool("full", false, "从 "+job.ValuationFrom+" 起全部重算（默认只补没算过的与最近几天）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	done := make(chan struct{})
	go func() {
		printed := 0
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if st := a.runner.Current(); st != nil {
					for ; printed < len(st.Log); printed++ {
						fmt.Println(st.Log[printed])
					}
				}
			}
		}
	}()
	st, err := a.runner.RunValuation(ctx, *full)
	close(done)
	if err != nil {
		return err
	}
	for _, line := range st.Log[max(0, len(st.Log)-2):] {
		fmt.Println(line)
	}
	if st.State != "done" {
		return fmt.Errorf("结束状态：%s", st.State)
	}
	return nil
}

func cmdAuditBars(args []string) error {
	fs := flag.NewFlagSet("audit-bars", flag.ContinueOnError)
	path := fs.String("db", defaultDBPath(), "已有的 mt.db 路径")
	from := fs.String("from", "", "核对起日（含）")
	to := fs.String("to", "", "核对止日（含）")
	apply := fs.Bool("apply", false, "修复核对通过的腾讯除权乘数")
	confirmed := fs.Bool("confirm-backup", false, "确认已停服并备份整个数据目录")
	ohlcv := fs.Bool("with-ohlcv", false, "同时覆盖已核对的开高低与成交量额，可能替换手工或盘后包数据")
	all := fs.Bool("all", false, "逐只核对本地股票清单，只报告差异")
	if err := fs.Parse(args); err != nil {
		return err
	}
	codes := fs.Args()
	if err := job.CheckAuditRange(codes, *from, *to, *all); err != nil {
		return err
	}
	if *all && *apply {
		return errors.New("-all 仅限预览，写入时请指定股票代码")
	}
	if *apply && !*confirmed {
		return errors.New("写入前请先停服并备份整个数据目录，再加 -confirm-backup 确认")
	}
	if !*apply && (*ohlcv || *confirmed) {
		return errors.New("预览不接受写入确认参数")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	st, err := store.OpenBarAudit(ctx, *path, *apply)
	if err != nil {
		return err
	}
	defer st.Close()
	if *all {
		list, err := st.StockList(ctx)
		if err != nil {
			return err
		}
		for _, item := range list {
			if item.Kind == ds.KindStock {
				codes = append(codes, item.Code)
			}
		}
		if len(codes) == 0 {
			fmt.Println("本地清单没有股票")
			return nil
		}
	}
	cfg, _, _, ok, err := st.LoadAppConfig(ctx)
	if err != nil {
		return err
	}
	if !ok {
		cfg = config.Default()
	}
	if !slices.Contains(cfg.Stocks.SourceList(), "tdx") {
		return errors.New("请先启用通达信个股数据源")
	}
	src, err := ds.BuildStock("tdx", ds.Env{Now: time.Now, Options: cfg.Stocks.Options["tdx"]})
	if err != nil {
		return err
	}
	r := job.NewRunner(st, nil, market.CN, cfg.BackfillStartTime())
	r.SetStocks([]ds.StockSource{src}, 1)
	return r.AuditBars(ctx, codes, *from, *to, job.BarAuditOptions{Apply: *apply, WithOHLCV: *ohlcv}, os.Stdout)
}
