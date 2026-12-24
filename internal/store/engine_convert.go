package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 普通版（SQLite）的行情库转成 DuckDB 文件时怎么搬数据、怎么核对、怎么报进度。文件的改名、备份与续转在 engine_file.go。
//
// 原来每 1,000 行拼一条 INSERT … VALUES … ON CONFLICT，全市场数据要 5 小时，几乎都花在 DuckDB 解析参数和逐条查冲突上：
// 同一份数据光是读只要几十秒。现在用 DuckDB 的批量追加接口，目标表是新建的空表，不用查冲突。

// ConvertProgress 是转换到哪一步了。
type ConvertProgress struct {
	Library   string        // 正在转换的库：行情库 / 盘口库
	Percent   int           // 这个库完成的百分比，0–99
	Elapsed   time.Duration // 这个库已经用的时间
	Remaining time.Duration // 估计还要多久；刚开始、还估不出来时为 0
}

// String 是写给人看的一句进度，日志和等待页共用。
func (p ConvertProgress) String() string {
	used := "不到 1 分钟"
	if p.Elapsed >= time.Minute {
		used = " " + convertDuration(p.Elapsed.Truncate(time.Minute))
	}
	text := fmt.Sprintf("%s已完成 %d%%，已用%s", p.Library, p.Percent, used)
	switch {
	case p.Remaining <= 0:
		return text
	case p.Remaining < time.Minute:
		return text + "，还要不到 1 分钟"
	}
	return text + "，大约还要 " + convertDuration(p.Remaining)
}

// OnConvertProgress 在转换过程中大约每秒调用一次（mt serve 借此在等待页上写进度）；可以为 nil。
var OnConvertProgress func(ConvertProgress)

// appendCommitRows：每写这么多行提交一次。主键索引在一个事务里全在内存，全市场 1,772 万行一次提交会超出小内存容器的 memory_limit。
var appendCommitRows int64 = 1_000_000

const (
	convertReportEvery = time.Second
	convertLogEvery    = 30 * time.Second
	// convertEstimateAfter：开始这么久之后才估剩余时间，太早估不准。
	convertEstimateAfter = 5 * time.Second
)

// convertMeter 按“行数 × 列数”算进度：列多的表一行要搬得多，只按行数估剩余时间会差几倍。
type convertMeter struct {
	library          string
	total, done      int64 // 单元格数；total 是估计值
	began            time.Time
	reported, logged time.Time
	now              func() time.Time
}

func newConvertMeter(library string, total int64) *convertMeter {
	m := &convertMeter{library: library, total: total, now: time.Now}
	m.began = m.now()
	m.logged = m.began
	return m
}

func (m *convertMeter) progress(current int64) ConvertProgress {
	p := ConvertProgress{Library: m.library, Elapsed: m.now().Sub(m.began)}
	if m.total <= 0 {
		return p
	}
	frac := min(float64(m.done+current)/float64(m.total), 0.99)
	p.Percent = int(frac * 100)
	if p.Elapsed >= convertEstimateAfter && frac > 0 {
		p.Remaining = time.Duration(float64(p.Elapsed) * (1 - frac) / frac)
	}
	return p
}

// step 报告当前这张表已经搬了多少单元格；到时间才真的往外报。
func (m *convertMeter) step(table string, current int64) {
	now := m.now()
	if now.Sub(m.reported) < convertReportEvery {
		return
	}
	m.reported = now
	p := m.progress(current)
	if OnConvertProgress != nil {
		OnConvertProgress(p)
	}
	if now.Sub(m.logged) >= convertLogEvery {
		m.logged = now
		log.Printf("store/duckdb: 正在转换：%s（%s）", p, table)
	}
}

// convertDuration 把一分钟以上的时长写成“3 分钟”“1 小时 5 分钟”，零头进位。
func convertDuration(d time.Duration) string {
	minutes := int(math.Ceil(d.Minutes()))
	switch {
	case minutes < 60:
		return strconv.Itoa(minutes) + " 分钟"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + " 小时"
	}
	return fmt.Sprintf("%d 小时 %d 分钟", minutes/60, minutes%60)
}

// estimateRows 估一张 SQLite 表的行数，只用来算进度：有 rowid 的取最大值（马上就有），没有的才数一遍。
func estimateRows(ctx context.Context, src *sql.DB, table string) (int64, error) {
	var n sql.NullInt64
	if err := src.QueryRowContext(ctx, `SELECT max(rowid) FROM `+quoteIdent(table)).Scan(&n); err == nil {
		return n.Int64, nil
	}
	err := src.QueryRowContext(ctx, `SELECT count(*) FROM `+quoteIdent(table)).Scan(&n)
	return n.Int64, err
}

// countValues 数一张表的行数和每一列的非空个数（第 0 项是行数）。
func countValues(ctx context.Context, db *sql.DB, table string, cols []string) ([]int64, error) {
	exprs := make([]string, 0, len(cols)+1)
	exprs = append(exprs, "count(*)")
	for _, c := range cols {
		exprs = append(exprs, "count("+quoteIdent(c)+")")
	}
	counts, ptrs := make([]int64, len(exprs)), make([]any, len(exprs))
	for i := range counts {
		ptrs[i] = &counts[i]
	}
	err := db.QueryRowContext(ctx, "SELECT "+strings.Join(exprs, ",")+" FROM "+quoteIdent(table)).Scan(ptrs...)
	return counts, err
}

// verifyConverted 核对刚搬完的表：行数、每一列的非空个数都要和读出来的一致。对不上就当转换失败，备份还在。
func verifyConverted(ctx context.Context, dst *sql.DB, table string, cols []string, want []int64) error {
	got, err := countValues(ctx, dst, table, cols)
	if err != nil {
		return err
	}
	for i := range got {
		if got[i] == want[i] {
			continue
		}
		if i == 0 {
			return &convertDataError{fmt.Errorf("核对没通过：读出 %d 行，写进去 %d 行", want[0], got[0])}
		}
		return &convertDataError{fmt.Errorf("核对没通过：%s 列读出 %d 个值，写进去 %d 个", cols[i-1], want[i], got[i])}
	}
	return nil
}

// convertTable 搬一张表并核对，返回行数。列类型不认识时（目前没有这样的表）退回逐批 INSERT，由 DuckDB 自己转换类型。
func convertTable(ctx context.Context, src, dst *sql.DB, table string, cols []string, label string, step func(rows int64)) (int64, error) {
	counts, ok, err := appendTable(ctx, src, dst, table, cols, step)
	if err != nil {
		return 0, err
	}
	if !ok {
		list := joinIdents(cols)
		if _, err := copyTableStream(ctx, src, dst, label, quoteIdent(table), list,
			"INSERT INTO "+quoteIdent(table)+"("+list+")", len(cols), max(1, min(1000, 30000/len(cols)))); err != nil {
			return 0, err
		}
		if counts, err = countValues(ctx, src, table, cols); err != nil {
			return 0, err
		}
	}
	return counts[0], verifyConverted(ctx, dst, table, cols, counts)
}

func joinIdents(cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteIdent(c)
	}
	return strings.Join(quoted, ",")
}

// valueConverter 把 SQLite 读出的一个非空值转成 DuckDB 列要的类型。SQLite 的列类型只是建议，同一列里可能混着整数、小数和文字。
type valueConverter func(any) (any, error)

func converterFor(duckType string) valueConverter {
	switch duckType {
	case "INTEGER":
		return func(v any) (any, error) {
			n, err := toInt64(v)
			if err == nil && (n < math.MinInt32 || n > math.MaxInt32) {
				err = fmt.Errorf("%d 超出 INTEGER 的范围", n)
			}
			return int32(n), err
		}
	case "BIGINT":
		return func(v any) (any, error) { return toInt64(v) }
	case "DOUBLE":
		return func(v any) (any, error) { return toFloat64(v) }
	case "VARCHAR":
		return toText
	}
	return nil
}

func toInt64(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x), nil
		}
	case string:
		return strconv.ParseInt(strings.TrimSpace(x), 10, 64)
	}
	return 0, fmt.Errorf("%v（%T）不是整数", v, v)
}

func toFloat64(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case int64:
		return float64(x), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(x), 64)
	}
	return 0, fmt.Errorf("%v（%T）不是数字", v, v)
}

// toText 返回字节串：追加器对 string 按 C 字符串处理，遇到 \x00 会把后半截悄悄丢掉，对 []byte 才按长度写。
// DuckDB 的文字列只收合法的 UTF-8，不合法的报错，不替换也不丢字。
func toText(v any) (any, error) {
	var text []byte
	switch x := v.(type) {
	case string:
		text = []byte(x)
	case []byte:
		text = x
	case int64:
		text = strconv.AppendInt(nil, x, 10)
	case float64:
		text = strconv.AppendFloat(nil, x, 'g', -1, 64)
	default:
		return nil, fmt.Errorf("%v（%T）不是文字", v, v)
	}
	if !utf8.Valid(text) {
		return nil, fmt.Errorf("%q 不是合法的 UTF-8 文字", text)
	}
	return text, nil
}

// convertDataError 是数据本身的问题：再启动还会在同一处失败，重试没有用。
type convertDataError struct{ err error }

func (e *convertDataError) Error() string { return e.err.Error() }
func (e *convertDataError) Unwrap() error { return e.err }

// isConvertDataError 判断转换失败是不是数据本身的问题：值转不了、核对不过，或违反主键、非空约束。
func isConvertDataError(err error) bool {
	if _, ok := errors.AsType[*convertDataError](err); ok {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "constraint")
}

// convertFailure 说明一次转换失败：错在哪、原来的数据在哪、怎么换回普通版继续用。
func convertFailure(files []analyticalFile, cause error) error {
	var b strings.Builder
	b.WriteString("行情库转换成 DuckDB 没有成功，程序没有启动。原来的数据没有动，都在备份里。\n  原因：")
	b.WriteString(cause.Error())
	if isConvertDataError(cause) {
		b.WriteString("\n  这是数据本身的问题，再启动还会在同一处失败，不用反复重试。")
	} else {
		b.WriteString("\n  处理好上面的原因后再启动（例如磁盘满了先腾出空间），会从备份重新转换。")
	}
	var move, restore []string
	for _, f := range files {
		path := f.path
		f, err := inspectAnalyticalFile(path) // 转换过程中文件改过名，重新看一遍
		if err != nil || !f.backup {
			continue
		}
		if f.exists {
			move = append(move, filepath.Base(path))
		}
		restore = append(restore, f.restoreHint())
	}
	if len(restore) > 0 {
		fmt.Fprintf(&b, "\n  想先用回普通版：停掉程序，在数据目录 %s 里", filepath.Dir(files[0].path))
		if len(move) > 0 {
			fmt.Fprintf(&b, "先移走 %s，再", strings.Join(move, "、"))
		}
		fmt.Fprintf(&b, "把 %s，然后换成普通版启动（镜像标签不带 -duckdb）。", strings.Join(restore, "，"))
	}
	return &convertFailedError{b.String(), cause}
}

type convertFailedError struct {
	text  string
	cause error
}

func (e *convertFailedError) Error() string { return e.text }
func (e *convertFailedError) Unwrap() error { return e.cause }
