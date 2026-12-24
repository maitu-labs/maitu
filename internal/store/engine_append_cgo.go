//go:build cgo

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"

	duckdb "github.com/duckdb/duckdb-go/v2"
)

// appendTable 按 SQLite 文件里的存放顺序顺着读一张表，用 DuckDB 的批量追加接口写进已经建好的同名空表。
// 返回读出的行数和每一列的非空个数（第 0 项是行数），供写完后核对。比拼 INSERT … VALUES 快几十倍（见 engine_convert.go）。有列的类型不认识时返回 ok=false，一行也不写。
func appendTable(ctx context.Context, src, dst *sql.DB, table string, cols []string, step func(rows int64)) (counts []int64, ok bool, err error) {
	conn, err := dst.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	defer conn.Close()
	convert, ok, err := columnConverters(ctx, conn, table, cols)
	if err != nil || !ok {
		return nil, false, err
	}
	counts = make([]int64, len(cols)+1)
	rows, err := src.QueryContext(ctx, "SELECT "+joinIdents(cols)+" FROM "+quoteIdent(table))
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()

	var app *duckdb.Appender
	begin := func() error {
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			return err
		}
		return conn.Raw(func(c any) error {
			var err error
			app, err = duckdb.NewAppenderWithColumns(c.(driver.Conn), "", "", table, cols)
			return err
		})
	}
	commit := func() error {
		if app == nil {
			return nil
		}
		err := app.Close()
		app = nil
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, "COMMIT")
		return err
	}
	defer func() {
		if app != nil { // 出错退出：放掉还没提交的部分
			err = errors.Join(err, app.Close())
		}
		if err != nil {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	values, ptrs, args := make([]any, len(cols)), make([]any, len(cols)), make([]driver.Value, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	for rows.Next() {
		if app == nil {
			if err := begin(); err != nil {
				return counts, true, err
			}
		}
		if err := rows.Scan(ptrs...); err != nil {
			return counts, true, err
		}
		for i, v := range values {
			if v == nil {
				args[i] = nil
				continue
			}
			if args[i], err = convert[i](v); err != nil {
				return counts, true, &convertDataError{fmt.Errorf("第 %d 行 %s 列：%w", counts[0]+1, cols[i], err)}
			}
			counts[i+1]++
		}
		if err := app.AppendRow(args...); err != nil {
			return counts, true, err
		}
		counts[0]++
		if counts[0]%2048 == 0 {
			step(counts[0])
		}
		if counts[0]%appendCommitRows == 0 {
			if err := commit(); err != nil {
				return counts, true, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return counts, true, err
	}
	if err := commit(); err != nil {
		return counts, true, err
	}
	return counts, true, nil
}

// columnConverters 按 DuckDB 表里每一列的类型给出转换函数；有不认识的类型时 ok=false。
func columnConverters(ctx context.Context, conn *sql.Conn, table string, cols []string) ([]valueConverter, bool, error) {
	rows, err := conn.QueryContext(ctx, `SELECT column_name, data_type FROM duckdb_columns() WHERE database_name=current_database() AND schema_name=current_schema() AND table_name=?`, table)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	types := map[string]string{}
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			return nil, false, err
		}
		types[name] = typ
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out := make([]valueConverter, len(cols))
	for i, c := range cols {
		if out[i] = converterFor(types[c]); out[i] == nil {
			return nil, false, nil
		}
	}
	return out, true, nil
}
