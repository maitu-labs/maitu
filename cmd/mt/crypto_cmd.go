package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"market-thermometer/internal/plugin/ext"
)

func cmdCrypto(args []string) error {
	perpOnly := len(args) > 0 && args[0] == "perp-sync"
	resetOnly := len(args) > 0 && args[0] == "perp-reset"
	if perpOnly || resetOnly {
		args = args[1:]
	}
	fs := flag.NewFlagSet("crypto", flag.ExitOnError)
	yes := fs.Bool("yes", false, "perp-reset: 实际执行删除（不带该标志只预览行数）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	defer a.store.Close()
	defer ext.CloseAll()
	if resetOnly {
		return cmdCryptoPerpReset(a, *yes)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if perpOnly {
		if !a.crypto.PerpConfigured() {
			return errors.New("crypto.perp 未启用或未配置 venues/symbols（用法：mt crypto perp-sync -db <path>）")
		}
		err = a.crypto.PerpSyncOnce(ctx)
	} else {
		if !a.crypto.Configured() {
			return errors.New("未安装或未启用加密行情插件，请在 Web「插件与模块」页面一键安装币安或欧易插件")
		}
		err = a.crypto.SyncOnce(ctx)
	}
	for _, line := range a.crypto.Status().Log {
		fmt.Println(line)
	}
	return err
}

// cmdCryptoPerpReset 显式清空永续数据（RN4）：不带 -yes 只预览行数，绝不触碰现货行。
// 不做启动时自动迁移：只在用户运行 mt crypto perp-reset -db <path> -yes 时执行。
func cmdCryptoPerpReset(a *app, yes bool) error {
	ctx := context.Background()
	c, err := a.store.PerpCounts(ctx)
	if err != nil {
		return err
	}
	if !yes {
		fmt.Printf("perp-reset 预览：永续 K 线 %d 行、资金费率 %d 行、持仓量 %d 行、多空比 %d 行、主动买卖比与大户多空比 %d 行（现货不受影响）\n", c.Bars, c.Funding, c.OI, c.LSR, c.Flow)
		fmt.Println("执行删除请追加 -yes：mt crypto perp-reset -db <path> -yes")
		return nil
	}
	got, err := a.store.ResetPerp(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("perp-reset 已删除：永续 K 线 %d 行、资金费率 %d 行、持仓量 %d 行、多空比 %d 行、主动买卖比与大户多空比 %d 行（现货不受影响）\n", got.Bars, got.Funding, got.OI, got.LSR, got.Flow)
	return nil
}
