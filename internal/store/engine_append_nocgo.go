//go:build !cgo

package store

import (
	"context"
	"database/sql"
)

// appendTable 只有 DuckDB 版用得到（普通版不做转换）。
func appendTable(context.Context, *sql.DB, *sql.DB, string, []string, func(int64)) ([]int64, bool, error) {
	return nil, false, nil
}
