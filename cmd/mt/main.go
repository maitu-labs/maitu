// mt 市场波段温度计。
//
//	mt serve  [-db data/mt.db] [-listen 127.0.0.1:8080] [-trust-proxy] [-trusted-proxies CIDR,…] [-schedule=false]  启动 Web 服务与定时任务（代理参数也可用 MT_TRUST_PROXY / MT_TRUSTED_PROXIES）
//	mt sync   [-db data/mt.db] [-full]   命令行同步数据
//	mt rebuild-market [-db data/mt.db] -yes  仅在单独恢复的个人库副本上重置行情进度
//	mt breadth [-db data/mt.db] [-full] [-refetch 代码,代码]  同步个股日线并计算市场广度
//	mt score  [-db data/mt.db]           按生效参数重算全部得分
//	mt import-bars [-db data/mt.db] [-source 名称] 文件.csv  导入日线（code,date,close[,mult]）
//	mt ext-backfill [-db data/mt.db] [-from 2015-01-01]  回填 A 股 OHLC、成交、估值
//	mt audit-bars -from YYYY-MM-DD -to YYYY-MM-DD [-apply] 600000 ...  用通达信核对历史日线
//	mt ohlc-backfill [-db data/mt.db]                 补齐只有收盘价的日线（向个股数据源重拉开高低与成交量）
//	mt valuation [-db data/mt.db] [-full]           补齐个股估值（通达信股本与财报 × 本地日线推算市值、PE、PB）
//	mt gapfill [-db data/mt.db] -source tencent 代码…    用数据源补齐个股日线缺口
//	mt hashpw                            从标准输入读口令，输出 bcrypt 哈希
//	mt doctor [-db data/mt.db] [-json] [-offline]  只读诊断：三库文件与引擎、代理、各免费上游一次轻量探测
package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strings"
	_ "time/tzdata"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/web"

	_ "market-thermometer/internal/datasource/binance" // X2：注册内置币安源（现货镜像降级 + 永续），与 okx 一样优先于同名外部插件
	_ "market-thermometer/internal/derived/ma200"
	"market-thermometer/internal/plugin"
	_ "market-thermometer/internal/strategy/thermometer"
)

var (
	version   = "dev"
	commit    = "none"
	buildDate = "unknown"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	plugin.SetHostVersion(version) // 插件协议 v2：握手下发 hostVersion，并按 minHostVersion 校验
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe(os.Args[2:])
	case "sync":
		err = cmdSync(os.Args[2:])
	case "rebuild-market":
		err = cmdRebuildMarket(os.Args[2:])
	case "breadth":
		err = cmdBreadth(os.Args[2:])
	case "import-bars":
		err = cmdImportBars(os.Args[2:])
	case "ext-backfill":
		err = cmdExtBackfill(os.Args[2:])
	case "audit-bars":
		err = cmdAuditBars(os.Args[2:])
	case "ohlc-backfill":
		err = cmdOHLCBackfill(os.Args[2:])
	case "valuation":
		err = cmdValuation(os.Args[2:])
	case "polymarket":
		err = cmdPM(os.Args[2:])
	case "crypto":
		err = cmdCrypto(os.Args[2:])
	case "news":
		err = cmdNews(os.Args[2:])
	case "tdx":
		err = cmdTDX(os.Args[2:])
	case "calendar":
		err = cmdCalendar(os.Args[2:])
	case "pmbook":
		err = cmdPMBook(os.Args[2:])
	case "pmeval":
		err = cmdPMEval(os.Args[2:])
	case "gapfill":
		err = cmdGapFill(os.Args[2:])
	case "score":
		err = cmdScore(os.Args[2:])
	case "readbar-backtest":
		err = cmdReadbarBacktest(os.Args[2:])
	case "us-backfill":
		err = cmdUSBackfill(os.Args[2:])
	case "config":
		err = cmdConfig(os.Args[2:])
	case "plugin":
		err = cmdPlugin(os.Args[2:])
	case "hashpw":
		err = cmdHashPW()
	case "healthcheck":
		err = cmdHealthcheck(os.Args[2:])
	case "doctor":
		err = cmdDoctor(os.Args[2:])
	case "mcp":
		err = cmdMCP(os.Args[2:])
	case "probe":
		err = cmdProbe(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("mt %s (commit %s, built %s)\n", version, commit, buildDate)
		return
	default:
		usage()
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "脉图投研 Market Terminal (mt) — 本地多市场量化投研与模拟交易终端")
	fmt.Fprintln(os.Stderr, "用法: mt serve|sync|rebuild-market|breadth|score|readbar-backtest|us-backfill|config|plugin|crypto|news|tdx|calendar|mcp|polymarket|pmbook|pmeval|gapfill|import-bars|ext-backfill|audit-bars|ohlc-backfill|valuation|hashpw|healthcheck|doctor|probe|version [-db data/mt.db] [-listen 127.0.0.1:8080]")
	os.Exit(2)
}

func cmdHashPW() error {
	fmt.Fprint(os.Stderr, "输入登录口令（至少 10 位）：")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	pw := strings.TrimRight(line, "\r\n")
	if err := web.CheckNewPassword(pw); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	fmt.Printf("admin_password_hash: %q\n", string(h))
	return nil
}
