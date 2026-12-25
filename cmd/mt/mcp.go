package main

import (
	"context"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"market-thermometer/internal/datasource/cninfo"
	"market-thermometer/internal/datasource/research"
	"market-thermometer/internal/job"
	"market-thermometer/internal/mcpserver"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/web"
)

// cmdMCP：mt mcp [-db data/mt.db]（P10-B3）。以 MCP stdio 服务端暴露只读投研工具，供 Claude Code / Antigravity / Cursor 等接入。
// stdout 只输出 JSON-RPC 帧：启动第一时间把标准库日志切到 stderr；不启动 Web 监听与定时写任务。
// mt mcp -remote <url> [-token-file <path>]（WP-13）：stdio→HTTP 桥接到远端 /api/mcp，不打开任何本地数据库。
func cmdMCP(args []string) error {
	log.SetOutput(os.Stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMCP(ctx, args, os.Stdin, os.Stdout)
}

func runMCP(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	log.SetOutput(os.Stderr)
	if remoteMCPRequested(args) {
		return runMCPRemote(ctx, args, in, out) // 远程模式：不调用 setup()，不碰本地数据目录
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	srv := web.New(web.Options{
		AI:           a.ai,
		Config:       a.cfg,
		ConfigSource: a.cfgSource,
		Crypto:       a.crypto,
		Modules:      job.NewModuleGate(a.store, a.currentCfg),
		TDXMonitor:   a.tdxMonitor,
		Research: job.NewResearchData(a.store, job.LiveResearchSources{
			Client: research.New(directHTTP(20 * time.Second)), Cninfo: cninfo.New(directHTTP(20 * time.Second)),
		}),
	}, a.store, a.hub, a.runner)
	defer srv.Close()
	reg := srv.AIToolRegistry()
	log.Printf("mt mcp 已就绪：%d 个只读投研工具（stdio，Ctrl+C 或关闭输入退出）", len(reg.Infos()))
	err = mcpserver.New(reg, "maitu", version).Serve(ctx, in, out)
	log.Printf("mt mcp 已退出")
	if err == context.Canceled {
		return nil
	}
	return err
}
