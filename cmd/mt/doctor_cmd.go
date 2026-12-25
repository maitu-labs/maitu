package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/cninfo"
	_ "market-thermometer/internal/datasource/csindex"   // 注册中证指标源
	_ "market-thermometer/internal/datasource/eastmoney" // 注册东财指标源
	newsds "market-thermometer/internal/datasource/news"
	"market-thermometer/internal/datasource/szse"
	_ "market-thermometer/internal/datasource/tencent" // 注册腾讯个股源
	"market-thermometer/internal/doctor"
	"market-thermometer/internal/store"
)

// cmdDoctor：mt doctor [-db data/mt.db] [-tick-db 路径] [-json] [-offline] [-timeout 20s]
// 只读诊断：检查三库文件与引擎格式、代理设置，并对每个免费上游做一次轻量探测；
// 全部健康退出码 0，有失败项退出码 1。不调用 setup()：不建库、不跑迁移、不碰运行中 serve 的 DuckDB 文件锁。
func cmdDoctor(args []string) error {
	code, err := runDoctor(context.Background(), args, os.Stdout)
	if err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// doctorProbeSet 构造上游探测列表（测试可替换为假探测，CI 没有外网）。
var doctorProbeSet = doctorProbes

func runDoctor(ctx context.Context, args []string, out io.Writer) (int, error) {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dbFlag := fs.String("db", "", "SQLite 主数据库路径（默认 MT_DB 或 data/mt.db）")
	tickFlag := fs.String("tick-db", "", "可选：旧盘口 SQLite 来源或 .duckdb 目标（默认 MT_TICK_DB）")
	jsonOut := fs.Bool("json", false, "输出 JSON（stdout 只有 JSON）")
	offline := fs.Bool("offline", false, "只检查本地存储与配置，不探测上游")
	timeout := fs.Duration("timeout", 20*time.Second, "每个上游探测的超时时间")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	if fs.NArg() > 0 {
		return 2, fmt.Errorf("mt doctor 不接受位置参数：%v", fs.Args())
	}
	dbPath := strings.TrimSpace(*dbFlag)
	if dbPath == "" {
		dbPath = defaultDBPath()
	}
	tickPath := strings.TrimSpace(*tickFlag)
	if tickPath == "" {
		tickPath = strings.TrimSpace(os.Getenv("MT_TICK_DB"))
	}

	r := &doctor.Report{Version: version, Engine: store.AnalyticalEngine, DataDir: filepath.Dir(dbPath), GeneratedAt: time.Now()}
	r.Add(engineCheck())
	meta, metaErr := store.InspectMeta(ctx, dbPath)
	for _, f := range store.DiagnoseFiles(dbPath, tickPath) {
		r.Add(fileCheck(f, meta, metaErr))
	}
	cfg := meta.Config
	r.Add(configCheck(meta, metaErr))
	if cfg == nil {
		cfg = config.Default()
	}
	r.Add(proxyCheck(ctx, cfg, *offline))
	r.Add(envProxyCheck())

	probes := doctorProbeSet(cfg)
	if *offline {
		for _, c := range doctor.SkippedProbes(probes, "-offline 未探测", meta.SourceHealth) {
			r.Add(c)
		}
	} else {
		for _, c := range doctor.RunProbes(ctx, probes, *timeout, meta.SourceHealth) {
			r.Add(c)
		}
	}
	r.Add(doctor.HistoryCheck(meta.SourceHealth, probes))
	r.History = meta.SourceHealth
	r.Finish()

	var err error
	if *jsonOut {
		err = doctor.WriteJSON(out, r)
	} else {
		err = doctor.WriteTable(out, r)
	}
	if err != nil {
		return 1, err
	}
	return r.ExitCode(), nil
}

func engineCheck() doctor.Check {
	detail := "纯 Go SQLite 回退（CGO_ENABLED=0）：market.duckdb / tick.duckdb 实际是 SQLite 文件"
	if store.AnalyticalEngine == "duckdb" {
		detail = "DuckDB（CGO_ENABLED=1）"
	}
	return doctor.Check{Group: doctor.GroupStorage, Name: "分析引擎", Status: doctor.OK, Detail: detail}
}

var fileRoleNames = map[string]string{"meta": "主库", "market": "投研主库", "tick": "高频盘口库", "legacy-tick": "旧盘口库"}

func fileCheck(f store.FileDiagnosis, meta store.MetaDiagnosis, metaErr error) doctor.Check {
	c := doctor.Check{Group: doctor.GroupStorage, Name: filepath.Base(f.Path) + " " + fileRoleNames[f.Role], Status: doctor.Status(f.Status), Detail: f.Detail}
	if f.Exists {
		c.Detail += " · " + humanBytes(f.Bytes)
	}
	if f.Role == "meta" && f.Exists {
		switch {
		case meta.SchemaErr != nil:
			c.Status, c.Detail = doctor.Fail, c.Detail+" · "+meta.SchemaErr.Error()
		case metaErr != nil:
			c.Status, c.Detail = doctor.Fail, c.Detail+" · 只读打开失败："+doctor.SafeText(metaErr.Error())
		case meta.Exists:
			c.Detail += fmt.Sprintf(" · 日志模式 %s · %d 张表", meta.JournalMode, meta.Tables)
			if meta.Schema < store.SchemaVersion {
				c.Detail += fmt.Sprintf(" · 数据结构下次启动时升级到版本 %d", store.SchemaVersion)
			} else {
				c.Detail += fmt.Sprintf(" · 数据结构版本 %d", meta.Schema)
			}
		}
	}
	c.Detail += " · " + f.Path
	return c
}

func configCheck(meta store.MetaDiagnosis, metaErr error) doctor.Check {
	c := doctor.Check{Group: doctor.GroupConfig, Name: "应用配置", Status: doctor.OK}
	switch {
	case metaErr != nil:
		c.Status, c.Detail = doctor.Warn, "无法读取库内配置，代理与新闻设置按内置默认检查"
	case !meta.Exists || meta.Config == nil:
		c.Status, c.Detail = doctor.Warn, "库中还没有配置：首次运行 mt serve 时会写入内置默认配置"
	default:
		c.Detail = "来源 " + meta.ConfigSource
	}
	return c
}

// proxyCheck 检查 http_proxy：格式、哪些模块使用、TCP 是否可达。只输出 scheme://host:port。
func proxyCheck(ctx context.Context, cfg *config.Config, offline bool) doctor.Check {
	c := doctor.Check{Group: doctor.GroupConfig, Name: "http_proxy", Status: doctor.OK}
	var users []string
	if cfg.News.Proxy {
		users = append(users, "新闻")
	}
	if cfg.Crypto.Proxy {
		users = append(users, "加密")
	}
	if cfg.Polymarket.Proxy {
		users = append(users, "Polymarket")
	}
	if cfg.AI.UseProxy {
		users = append(users, "AI")
	}
	usedBy := "无模块启用代理"
	if len(users) > 0 {
		usedBy = "启用代理的模块：" + strings.Join(users, "、")
	}
	summary, err := doctor.ProxySummary(cfg.HTTPProxy)
	switch {
	case err != nil:
		c.Status, c.Detail = doctor.Fail, err.Error()+"（启用代理的模块会请求失败）· "+usedBy
		return c
	case summary == "":
		c.Detail = "未配置（A 股数据源一律直连）· " + usedBy
		return c
	}
	c.Detail = summary + " · " + usedBy
	if offline {
		return c
	}
	u, _ := url.Parse(strings.TrimSpace(cfg.HTTPProxy))
	addr := u.Host
	if u.Port() == "" {
		port := "80"
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else if strings.HasPrefix(strings.ToLower(u.Scheme), "socks") {
			port = "1080"
		}
		addr = net.JoinHostPort(u.Hostname(), port)
	}
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	started := time.Now()
	conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
	c.LatencyMs = time.Since(started).Milliseconds()
	if err != nil {
		c.Status, c.Detail = doctor.Warn, c.Detail+" · 代理端口不可达："+doctor.ErrorSummary(err)
		return c
	}
	_ = conn.Close()
	return c
}

// envProxyCheck 列出进程环境里的代理变量（只输出 scheme://host:port）。mt 的数据源请求不读取它们。
func envProxyCheck() doctor.Check {
	c := doctor.Check{Group: doctor.GroupConfig, Name: "环境变量代理", Status: doctor.OK}
	var parts []string
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY"} {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			v = strings.TrimSpace(os.Getenv(strings.ToLower(name)))
		}
		if v == "" {
			continue
		}
		if name == "NO_PROXY" {
			parts = append(parts, name+" 已设置")
			continue
		}
		s, err := doctor.ProxySummary(v)
		if err != nil {
			s = "格式不正确"
		}
		parts = append(parts, name+"="+s)
	}
	if len(parts) == 0 {
		c.Detail = "未设置"
		return c
	}
	c.Detail = strings.Join(parts, "，") + " · 数据源请求不读取环境变量代理（仅 AI 在启用代理且未填 http_proxy 时使用）"
	return c
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// doctorProbes 对每个免费上游各做一次轻量只读请求，全部经各数据源原有的共享限速器与熔断：
// 东财走 ds.Eastmoney（datacenter，不碰会封 IP 的 push2his）、腾讯走 ds.TencentKline、
// 中证走 PaceCSIndex 与共享缓存、巨潮走自身限速。stockdb 是本地闭源服务，按约定不探测。
func doctorProbes(cfg *config.Config) []doctor.Probe {
	direct := directHTTP(20 * time.Second)
	newsClient := direct
	if tr, err := outboundTransport(cfg, cfg.News.Proxy); err == nil {
		newsClient = &http.Client{Timeout: 20 * time.Second, Transport: tr}
	}
	window := func() (time.Time, time.Time) {
		to := time.Now().In(ds.Shanghai)
		return to.AddDate(0, 0, -20), to
	}
	metric := func(source string, id ds.MetricID) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			src, err := ds.BuildSource(source, ds.Env{HTTP: direct, Now: time.Now})
			if err != nil {
				return "", err
			}
			from, to := window()
			pts, err := src.Fetch(ctx, id, from, to)
			if err != nil {
				return "", err
			}
			if len(pts) == 0 {
				return "", doctor.Warnf("近 20 天返回空数据")
			}
			return fmt.Sprintf("%s 近 20 天 %d 个点，最新 %s", id, len(pts), pts[len(pts)-1].Date), nil
		}
	}
	return []doctor.Probe{
		{Name: "东财 datacenter", Host: "datacenter-web.eastmoney.com", Run: metric("eastmoney", ds.CNBondY10)},
		{Name: "腾讯 K 线", Host: "web.ifzq.gtimg.cn", Run: func(ctx context.Context) (string, error) {
			src, err := ds.BuildStock("tencent", ds.Env{HTTP: direct, Now: time.Now})
			if err != nil {
				return "", err
			}
			from, to := window()
			bars, err := src.Bars(ctx, "600000", from.Format(time.DateOnly), to.Format(time.DateOnly))
			if err != nil {
				return "", err
			}
			if len(bars) == 0 {
				return "", doctor.Warnf("600000 近 20 天返回空日线")
			}
			return fmt.Sprintf("600000 日线 %d 根，最新 %s", len(bars), bars[len(bars)-1].Date), nil
		}},
		{Name: "通达信行情", Host: ds.TDXHealthHost, Run: func(ctx context.Context) (string, error) {
			from, to := window()
			bars, err := ds.FetchIndexDailyTDX(ctx, "000300", from, to, time.Now())
			if err != nil {
				return "", err
			}
			if len(bars) == 0 {
				return "", doctor.Warnf("000300 近 20 天返回空日线")
			}
			return fmt.Sprintf("000300 指数日线 %d 根，最新 %s", len(bars), bars[len(bars)-1].Date), nil
		}},
		{Name: "中证指数", Host: "www.csindex.com.cn", Run: metric("csindex", ds.CNHS300Close)},
		{Name: "财联社电报", Host: "www.cls.cn", Run: func(ctx context.Context) (string, error) {
			for _, src := range newsds.NewBuiltin(newsClient) {
				if src.Name() != "cls_telegraph" {
					continue
				}
				items, _, err := src.Fetch(ctx, "")
				if err != nil {
					return "", err
				}
				if len(items) == 0 {
					return "", doctor.Warnf("返回空列表")
				}
				return fmt.Sprintf("%d 条电报", len(items)), nil
			}
			return "", errors.New("未找到 cls_telegraph 新闻源")
		}},
		{Name: "深交所交易日历", Host: "www.szse.cn", Run: func(ctx context.Context) (string, error) {
			now := time.Now().In(ds.Shanghai)
			days, err := szse.New(direct).Month(ctx, now.Year(), int(now.Month()))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%d 月日历 %d 天", int(now.Month()), len(days)), nil
		}},
		{Name: "巨潮公告", Host: "www.cninfo.com.cn", Run: func(ctx context.Context) (string, error) {
			items, err := cninfo.New(direct).Latest(ctx, 30) // 与新闻源同一页大小：页太小时接口可能返回空列表
			if err != nil {
				return "", err
			}
			if len(items) == 0 {
				return "", doctor.Warnf("返回空列表")
			}
			return fmt.Sprintf("最新 %d 条公告", len(items)), nil
		}},
	}
}
