package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"market-thermometer/internal/store"
)

// 只在空目录中的个人库副本上执行。不走 setup，避免先建空行情库、升级或启动任务。
func cmdRebuildMarket(args []string) error {
	fs := flag.NewFlagSet("rebuild-market", flag.ContinueOnError)
	path := fs.String("db", defaultDBPath(), "单独恢复到空目录的个人库副本")
	yes := fs.Bool("yes", false, "确认已停机并另存原目录，重置副本里的行情进度和计算缓存")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || !*yes {
		return errors.New("请先停机，把个人库副本单独放进空目录，确认后执行 mt rebuild-market -db <副本路径> -yes")
	}
	if strings.TrimSpace(os.Getenv("MT_TICK_DB")) != "" {
		return errors.New("恢复个人库时请先取消 MT_TICK_DB，避免连到之前的盘口库")
	}
	if err := store.ResetMarketProgress(context.Background(), *path); err != nil {
		return err
	}
	fmt.Println("已重置个人库副本里的行情进度和计算缓存。请启动服务重新取数，未开启定时任务时在今日页点“开始初始化”。")
	return nil
}
