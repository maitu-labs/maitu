package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// 普通版（CGO=0）的行情库是 SQLite。全市场的“每只证券最近若干行”在 DuckDB 里一条窗口函数就够，SQLite 却要把约两千万行
// 从头扫一遍再逐只排序（选股首次 129 秒、因子研究 617 秒）。这里改成逐只按主键 (code, d) 取需要的那几行，窗口计算放到 Go 里做。
// DuckDB 版不走这里，原来的 SQL 不变。
//
// 结果必须和原 SQL 逐位相同，所以：求和照 SQLite 的 Kahan-Babuska-Neumaier 实现（kahanSum）；ln / exp 仍交给 SQLite 算
// （它自带的数学库和 Go 的 math 可能差最后一位），只有除权日才需要，次数很少；乘法结果都显式转成 float64，
// 防止 ARM 上编译器把乘加合成一步、少舍入一次。

// scanBatch 是一次占用只读连接处理的证券数：每批开一个短的读事务，批与批之间让出连接和名额，
// 长时间的扫描不会一直占着连接，也不会让 WAL 一直无法回收。
const scanBatch = 100

// scanGate 限制同时进行的全市场扫描。前台（用户在等）最多用 slots 个名额；后台任务一次只用一个，有前台扫描时先停下来等。
type scanGate struct {
	slots chan struct{}
	front atomic.Int64 // 正在进行（含排队）的前台扫描数
}

func newScanGate(n int) *scanGate { return &scanGate{slots: make(chan struct{}, max(1, n))} }

type backgroundScanKey struct{}

// BackgroundScan 标记一段全市场扫描是后台任务。后台扫描只用一个连接，用户在等别的结果时停下来让路；
// 用户正好来等这一份结果时调用 Promote，剩下的部分按前台的速度跑完。
type BackgroundScan struct{ promoted atomic.Bool }

// Promote 把这次后台扫描提升为前台。
func (b *BackgroundScan) Promote() { b.promoted.Store(true) }

// WithBackgroundScan 返回按后台任务扫描的 ctx。
func WithBackgroundScan(ctx context.Context) (context.Context, *BackgroundScan) {
	b := &BackgroundScan{}
	return context.WithValue(ctx, backgroundScanKey{}, b), b
}

func isBackgroundScan(ctx context.Context) bool {
	b, _ := ctx.Value(backgroundScanKey{}).(*BackgroundScan)
	return b != nil && !b.promoted.Load()
}

const scanYield = 50 * time.Millisecond

// pause 等一小会儿再看一次条件；ctx 结束时返回错误。
func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(scanYield):
		return nil
	}
}

func (g *scanGate) acquire(ctx context.Context) error {
	for isBackgroundScan(ctx) && g.front.Load() > 0 {
		if err := pause(ctx); err != nil {
			return err
		}
	}
	select {
	case g.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *scanGate) release() { <-g.slots }

// sqliteScan 是在一个 SQLite 库上逐只取数的执行器。不读引擎常量，测试可以拿它和 DuckDB 的结果对照。
type sqliteScan struct {
	db      *sql.DB
	gate    *scanGate
	workers int
}

// scanWorkers 是全市场扫描最多同时用几个只读连接（共 marketReadConns 个），其余留给轻量读取。
// 取核数的两倍：冷启动时大半时间在等磁盘，多几个并发能快三成左右。
func scanWorkers() int { return min(marketReadConns/2, 2*runtime.GOMAXPROCS(0)) }

func (s *Store) sqliteScan() *sqliteScan {
	return &sqliteScan{db: s.duckRead, gate: s.scans, workers: cap(s.scans.slots)}
}

// each 对 codes 逐只执行：begin 在每批的读事务里准备语句，返回处理第 i 只的函数。结果由调用方按下标写入，不需要加锁。
// 函数里只能用传入的 tx 查询：内存库只有一个连接，另开查询会死锁。
func (c *sqliteScan) each(ctx context.Context, codes []string, begin func(ctx context.Context, tx *sql.Tx) (func(i int, code string) error, error)) error {
	if len(codes) == 0 {
		return nil
	}
	if !isBackgroundScan(ctx) {
		c.gate.front.Add(1)
		defer c.gate.front.Add(-1)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var next atomic.Int64
	var wg sync.WaitGroup
	errs := make([]error, c.workers)
	for w := range c.workers {
		wg.Go(func() {
			for {
				// 后台扫描只有第一个在干活，其余等着：提升为前台后一起上。
				for w > 0 && isBackgroundScan(ctx) && int(next.Load()) < len(codes) {
					if pause(ctx) != nil {
						return
					}
				}
				lo := int(next.Add(scanBatch)) - scanBatch
				if lo >= len(codes) {
					return
				}
				if err := c.batch(ctx, codes, lo, min(lo+scanBatch, len(codes)), begin); err != nil {
					errs[w] = err
					cancel()
					return
				}
			}
		})
	}
	wg.Wait()
	// 一个出错会取消其余：优先报真正的原因，而不是被连带取消的那个。
	var first error
	for _, err := range errs {
		if err != nil && (first == nil || errors.Is(first, context.Canceled)) {
			first = err
		}
	}
	return first
}

func (c *sqliteScan) batch(ctx context.Context, codes []string, lo, hi int, begin func(context.Context, *sql.Tx) (func(int, string) error, error)) error {
	if err := c.gate.acquire(ctx); err != nil {
		return err
	}
	defer c.gate.release()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	do, err := begin(ctx, tx)
	if err != nil {
		return err
	}
	for i := lo; i < hi; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := do(i, codes[i]); err != nil {
			return err
		}
	}
	return nil
}

// prepareAll 在事务里准备多条语句；语句随事务结束关闭。
func prepareAll(ctx context.Context, tx *sql.Tx, queries ...string) ([]*sql.Stmt, error) {
	out := make([]*sql.Stmt, len(queries))
	for i, q := range queries {
		st, err := tx.PrepareContext(ctx, q)
		if err != nil {
			return nil, err
		}
		out[i] = st
	}
	return out, nil
}

// queryEach 执行语句并对每一行调用 scan。
func queryEach(ctx context.Context, st *sql.Stmt, scan func(*sql.Rows) error, args ...any) error {
	rows, err := st.QueryContext(ctx, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// codes 返回表里出现过的全部证券代码（升序）：每次用索引跳到下一个代码，约 7,500 次定位，不扫整张表。
func (c *sqliteScan) codes(ctx context.Context, table string) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT code FROM `+sqliteCodes(table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		out = append(out, code)
	}
	return out, rows.Err()
}

// kahanSum 与 SQLite 的 sum() / avg() 逐位一致（func.c 的 kahanBabuskaNeumaierStep）。
type kahanSum struct {
	sum, err float64
	n        int
}

func (k *kahanSum) step(r float64) {
	s := k.sum
	t := s + r
	if math.Abs(s) > math.Abs(r) {
		k.err += (s - t) + r
	} else {
		k.err += (r - t) + s
	}
	k.sum = t
}

func (k *kahanSum) add(r float64) { k.n++; k.step(r) }

// remove 对应滑动窗口移出一行（sumInverse）。
func (k *kahanSum) remove(r float64) { k.n--; k.step(-r) }

func (k *kahanSum) value() float64 {
	if math.IsNaN(k.err) || math.IsInf(k.err, 0) {
		return k.sum
	}
	return k.sum + k.err
}

func (k *kahanSum) avg() float64 { return k.value() / float64(k.n) }

// sqlMath 让 SQLite 计算 ln / exp，并记住最近一次 exp 的结果（两次除权之间累计值不变）。
type sqlMath struct {
	ctx      context.Context
	ln, exp  *sql.Stmt
	arg, val float64
	known    bool
}

func newSQLMath(ctx context.Context, tx *sql.Tx) (*sqlMath, error) {
	st, err := prepareAll(ctx, tx, `SELECT LN(?)`, `SELECT EXP(?)`)
	if err != nil {
		return nil, err
	}
	return &sqlMath{ctx: ctx, ln: st[0], exp: st[1]}, nil
}

// lnMult 返回 ln(mult)；mult 为 1 时直接是 0。
func (m *sqlMath) lnMult(mult float64) (v float64, err error) {
	if mult == 1 {
		return 0, nil
	}
	err = m.ln.QueryRowContext(m.ctx, mult).Scan(&v)
	return v, err
}

func (m *sqlMath) expOf(x float64) (float64, error) {
	if x == 0 {
		return 1, nil
	}
	if m.known && m.arg == x {
		return m.val, nil
	}
	if err := m.exp.QueryRowContext(m.ctx, x).Scan(&m.val); err != nil {
		return 0, err
	}
	m.arg, m.known = x, true
	return m.val, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
