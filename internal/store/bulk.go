package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// duckBulkChunk 是 DuckDB 多行 VALUES 每批行数（参数数 = 行数 × 列数，避免单语句绑定过多参数）。
const duckBulkChunk = 400

// sqliteBulkChunk 是 SQLite 多行 VALUES 每批行数（远低于 SQLITE_MAX_VARIABLE_NUMBER=32766）。
const sqliteBulkChunk = 500

// bulkUpsert writes rows in bounded multi-value INSERT statements. Callers
// provide the INSERT prefix and conflict clause so the helper works for both
// SQLite and DuckDB schemas without hiding table-specific rules.
func bulkUpsert(ctx context.Context, tx *sql.Tx, prefix, conflict string, columns int, rows [][]any, chunk int, day ...*int) error {
	if len(rows) == 0 {
		return nil
	}
	if chunk <= 0 {
		chunk = 500
	}
	for start := 0; start < len(rows); start += chunk {
		part := rows[start:min(start+chunk, len(rows))]
		values := make([]string, len(part))
		args := make([]any, 0, len(part)*columns)
		for i, row := range part {
			if len(row) != columns {
				return fmt.Errorf("bulk upsert row %d has %d columns, want %d", start+i, len(row), columns)
			}
			values[i] = "(" + strings.TrimSuffix(strings.Repeat("?,", columns), ",") + ")"
			args = append(args, row...)
		}
		query := prefix + strings.Join(values, ",") + conflict
		if len(day) != 0 {
			if _, err := changedDays(ctx, tx, day[0], query, args...); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

// changedDays 只统计 RETURNING 返回的实际变更，保留各批最早的影响日。
func changedDays(ctx context.Context, tx *sql.Tx, day *int, query string, args ...any) (int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return 0, err
		}
		if d >= 0 && (*day < 0 || d < *day) {
			*day = d
		}
		n++
	}
	return n, rows.Err()
}

// literalBulkChunk 是字面量多行 VALUES 每批行数。
const literalBulkChunk = 2000

// bulkInsertLiteral 用字面量多行 VALUES 写入只含数字、NULL 与受限标识串的行。DuckDB 绑定参数很慢：
// 实测 11 列 × 400 行一条约 0.36 秒（每行约 0.9 毫秒），同样的行写成字面量约 0.1 毫秒一行。
// 只接受 nil、int、int64、float64（NaN / ±Inf 记为 NULL）与匹配 literalIdent 的字符串，其余一律报错，
// 不会把任意文本拼进 SQL。
func bulkInsertLiteral(ctx context.Context, tx *sql.Tx, prefix string, rows [][]any, chunk int) error {
	if chunk <= 0 {
		chunk = literalBulkChunk
	}
	var sb strings.Builder
	for start := 0; start < len(rows); start += chunk {
		sb.Reset()
		sb.WriteString(prefix)
		for i, row := range rows[start:min(start+chunk, len(rows))] {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteByte('(')
			for j, v := range row {
				if j > 0 {
					sb.WriteByte(',')
				}
				if err := writeLiteral(&sb, v); err != nil {
					return fmt.Errorf("bulk literal row %d col %d: %w", start+i, j, err)
				}
			}
			sb.WriteByte(')')
		}
		if _, err := tx.ExecContext(ctx, sb.String()); err != nil {
			return err
		}
	}
	return nil
}

// literalIdent：可以写成字面量的字符串（证券代码一类的标识），不含引号与空白。
var literalIdent = regexp.MustCompile(`^[0-9A-Za-z._:-]{0,32}$`)

func writeLiteral(sb *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		sb.WriteString("NULL")
	case int:
		sb.WriteString(strconv.Itoa(x))
	case int64:
		sb.WriteString(strconv.FormatInt(x, 10))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			sb.WriteString("NULL")
		} else {
			// 'e' 指数形式：两种引擎都按 DOUBLE 解析（整数写法在 DuckDB 里可能被当成超长整型）。
			sb.WriteString(strconv.FormatFloat(x, 'e', -1, 64))
		}
	case string:
		if !literalIdent.MatchString(x) {
			return fmt.Errorf("string %q not allowed as literal", x)
		}
		sb.WriteByte('\'')
		sb.WriteString(x)
		sb.WriteByte('\'')
	default:
		return fmt.Errorf("type %T not allowed as literal", v)
	}
	return nil
}
