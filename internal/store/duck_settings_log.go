package store

import (
	"database/sql"
	"fmt"
	"log"
)

// logAnalyticalSettings 在打开两个分析库后打印 DuckDB 最终生效的内存上限与线程数（SQLite 回退时不打印）。
// 内存文件（测试用的 :memory:）不打印。
func logAnalyticalSettings(duckPath string, duck, tick *sql.DB) {
	if isMemoryPath(duckPath) {
		return
	}
	market, tickSettings := analyticalSettings(duck), analyticalSettings(tick)
	if market == "" && tickSettings == "" {
		return
	}
	container := "不限"
	if limit := ContainerMemoryLimit(); limit > 0 {
		container = fmt.Sprintf("%dMB", limit>>20)
	}
	log.Printf("DuckDB 设置：%s %s；%s %s（容器内存上限 %s）", marketDB, market, tickDB, tickSettings, container)
}
