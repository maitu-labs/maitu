package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
)

// cmdUSBackfill 用已安装的美股插件批量回补一批代码的长历史日线（五因子美股回测用，方案 U3）。
// 只对数据副本运行：DuckDB 同一文件不能两个进程同时写，先停掉用同一数据目录的 mt serve。
//
//	mt us-backfill -db data/mt.db -symbols universe.txt -from 2005-01-01 -to 2026-12-16 -done data/us-backfill.done
func cmdUSBackfill(args []string) error {
	fs := flag.NewFlagSet("us-backfill", flag.ExitOnError)
	symbolsPath := fs.String("symbols", "", "代码清单文件：每行一个统一写法的代码（如 AAPL、BRK.B），# 开头为注释")
	from := fs.String("from", "2005-01-01", "起始日期（美东当地日期，含）")
	to := fs.String("to", "", "结束日期（美东当地日期，含；留空为美东最近定稿日）")
	pace := fs.Duration("pace", 15*time.Second, "两只之间的间隔（每只两次插件调用）")
	cooldown := fs.Duration("cooldown", 10*time.Minute, "失败后熔断暂停多久")
	maxTrips := fs.Int("max-trips", 3, "连续失败几次后整批停止")
	donePath := fs.String("done", "", "进度文件：已完成的代码逐行追加，重跑时跳过（断点续跑）")
	out := fs.String("out", "", "结果 JSON（成功、失败与原因）输出路径，可选")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *symbolsPath == "" {
		return errors.New("缺少 -symbols")
	}
	symbols, err := readSymbolList(*symbolsPath)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	if *donePath != "" {
		if prev, err := readSymbolList(*donePath); err == nil {
			for _, s := range prev {
				done[s] = true
			}
		}
	}
	var todo []string
	for _, s := range symbols {
		if !done[s] {
			todo = append(todo, s)
		}
	}
	if *to == "" {
		*to = market.USMeta.LatestFinalDate(time.Now())
	}
	us := job.NewUSMarket(a.store, ds.Env{Now: time.Now})
	src, name, ok := us.Source()
	if !ok {
		return errors.New("没有安装提供美股数据的插件（插件页安装 us-market 后再运行）")
	}
	fmt.Fprintf(os.Stderr, "插件 %s：%d 只待回补（已完成 %d 只），区间 %s 至 %s，间隔 %v\n", name, len(todo), len(symbols)-len(todo), *from, *to, *pace)

	var doneFile *os.File
	if *donePath != "" {
		if doneFile, err = os.OpenFile(*donePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			return err
		}
		defer doneFile.Close()
	}
	yahoo := yahooHealthCheck(name)
	// 先让插件进程起来（market.meta 不访问上游），记下 Yahoo 失败次数的基线，第一只也能被检查到。
	if _, err := src.Meta(ctx, job.USMarketID); err == nil {
		_ = yahoo(ctx)
	}
	res := job.USBackfill(ctx, a.store, src, name, todo, job.USBackfillOptions{
		From: *from, To: *to, Pace: *pace, Cooldown: *cooldown, MaxTrips: *maxTrips,
		Check: yahoo,
		Done: func(sym string, _ int) {
			if doneFile != nil {
				_, _ = fmt.Fprintln(doneFile, sym)
			}
		},
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, time.Now().Format("15:04:05 ")+format+"\n", args...)
		},
	})
	if *out != "" {
		raw, _ := json.MarshalIndent(res, "", "  ")
		if err := os.WriteFile(*out, raw, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "完成 %d 只，失败 %d 只\n", len(res.OK), len(res.Failed))
	for sym, why := range res.Failed {
		fmt.Fprintf(os.Stderr, "  失败 %s：%s\n", sym, why)
	}
	if res.Aborted != "" {
		return errors.New("整批停止：" + res.Aborted)
	}
	return nil
}

// yahooHealthCheck 返回每只取完后的上游检查：让插件做一次 health.check，Yahoo 主机的失败次数比上次多了
// （插件在 Yahoo 失败后会改用腾讯、东财，这些备用源的历史短、口径不同），或 Yahoo 正在冷却，都算这只失败。
func yahooHealthCheck(name string) func(context.Context) error {
	var last int64 = -1
	return func(ctx context.Context) error {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		ext.CheckAllHealth(cctx)
		for _, h := range ext.HealthSnapshot() {
			if h.Manifest.Name != name || h.Status.Health == nil {
				continue
			}
			if h.Status.Health.Error != "" {
				return fmt.Errorf("插件健康检查失败：%s", h.Status.Health.Error)
			}
			var fails int64
			var cooling bool
			for _, u := range h.Status.Health.Upstreams {
				if strings.Contains(strings.ToLower(u.Host), "yahoo") {
					fails += u.Failures + u.Forbidden + u.RateLimited
					cooling = cooling || (u.CooldownUntil != nil && u.CooldownUntil.After(time.Now()))
				}
			}
			prev := last
			last = fails
			switch {
			case cooling:
				return errors.New("Yahoo 正在熔断冷却")
			case prev >= 0 && fails > prev:
				return fmt.Errorf("Yahoo 新增 %d 次失败（插件可能改用了备用源）", fails-prev)
			}
			return nil
		}
		return nil
	}
}

func readSymbolList(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	seen := map[string]bool{}
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		s := strings.ToUpper(strings.TrimSpace(sc.Text()))
		if i := strings.IndexByte(s, '#'); i >= 0 {
			s = strings.TrimSpace(s[:i])
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, sc.Err()
}
