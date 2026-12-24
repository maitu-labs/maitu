package job

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"market-thermometer/internal/store"
)

// 吃内存的全市场计算（因子研究、多因子回测）排队，不叠在一起跑。
//
// 实测（2026-12-24，全市场 1,772 万行日线，DuckDB 版，2GB 容器，程序自身内存）：启动预热约 1.1GB，一份因子研究 1.56GB，
// 因子研究 + 多因子回测 1.99GB，两份因子研究叠在一起 20 秒左右就被系统按内存不足杀掉。
//   - 因子研究不管容器多大，同一时刻只算一份；
//   - 容器内存限制低于 store.SmallContainerMemory（3GB）时，因子研究和多因子回测共用一个名额。多因子回测包括网页回测、策略对比、
//     卡片摘要、选股回测、选股预设回测、AI 工具，都经过 RunMultiFactorBacktest；预设回测的逐期筛选也在内，每一期单独排一次；
//   - 更大的容器（主实例 4GB）或不限内存时，多因子回测不排队：那里预设回测等后台任务单次可达 10 分钟，排队会让网页上的回测等到超时。
//
// 用户在等的先算：排队时排在后台任务前面；正在算的是后台任务时，让它停下、排到后面重算。
var heavyGate, factorGate = newComputeGates(store.ContainerMemoryLimit())

func newComputeGates(containerLimit int64) (heavy, factor *computeGate) {
	if containerLimit > 0 && containerLimit < store.SmallContainerMemory {
		shared := &computeGate{}
		return shared, shared
	}
	return nil, &computeGate{}
}

// computeMaxYields：同一个后台任务最多让几次，之后不再被打断，免得一直算不完。
const computeMaxYields = 3

var errComputeYield = errors.New("让路给用户在等的计算")

// ErrComputeBusy：排队等到请求超时仍没轮到（前面还有一份计算在跑），不是这次计算本身太慢。
var ErrComputeBusy = errors.New("前面还有一份计算在跑（小内存部署同一时刻只算一份），排队超时，请稍后再试")

type backgroundComputeKey struct{}

// BackgroundCompute 标记 ctx 里的计算没有用户在等（选股预设回测、策略卡片摘要）：给用户点的计算让路。
func BackgroundCompute(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundComputeKey{}, true)
}

func isBackgroundCompute(ctx context.Context) bool {
	v, _ := ctx.Value(backgroundComputeKey{}).(bool)
	return v
}

// computeGate 只有一个名额；nil 表示不排队。
type computeGate struct {
	mu      sync.Mutex
	running *ComputeTask
	waiting []*ComputeTask
}

// ComputeTask 是一份要排队的计算。字段由所在 computeGate 的锁保护。
type ComputeTask struct {
	gate       *computeGate
	label      string
	background bool
	yields     int
	granted    chan struct{}
	cancel     context.CancelCauseFunc // 正在算时才有
}

// NewFactorResearchTask 建一份因子研究的排队任务；background 表示没有用户在等。
func NewFactorResearchTask(background bool) *ComputeTask {
	return &ComputeTask{gate: factorGate, label: "因子研究", background: background}
}

// ComputeWait 供页面查询一次计算是不是在排队。
type ComputeWait struct {
	mu    sync.Mutex
	task  *ComputeTask
	since time.Time
}

type computeWaitKey struct{}

// WatchCompute 返回的 ctx 交给 RunMultiFactorBacktest 后，可以从 ComputeWait 查它排队的情况。
func WatchCompute(ctx context.Context) (context.Context, *ComputeWait) {
	w := &ComputeWait{since: time.Now()}
	return context.WithValue(ctx, computeWaitKey{}, w), w
}

// Watch 改为看着 t；一次请求里先后排几次队时，看最近的一次。
func (w *ComputeWait) Watch(t *ComputeTask) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.task = t
}

// Queued 在还没轮到时返回前面在算什么、已经等了多久；没有在排队时 behind 为空。
func (w *ComputeWait) Queued() (behind string, waited time.Duration) {
	w.mu.Lock()
	t := w.task
	w.mu.Unlock()
	if t == nil {
		return "", 0
	}
	queued, behind := t.Queued()
	if !queued {
		return "", 0
	}
	return behind, time.Since(w.since)
}

// Run 排到名额后执行 fn，返回后让出名额。后台任务被打断时重新排队、从头再算；ctx 取消时放弃排队或中断计算。
// 排队等到 ctx 超时返回 ErrComputeBusy。
func (t *ComputeTask) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	g := t.gate
	if g == nil {
		return fn(ctx)
	}
	for {
		if err := g.acquire(ctx, t); err != nil {
			return err
		}
		err := t.runGranted(ctx, fn)
		if err == nil || ctx.Err() != nil || !errors.Is(err, errComputeYield) {
			return err
		}
	}
}

// runGranted 在已经拿到名额时执行一次 fn；被打断时返回 errComputeYield。fn 出错或 panic 都会让出名额。
func (t *ComputeTask) runGranted(ctx context.Context, fn func(ctx context.Context) error) error {
	runCtx, cancel := context.WithCancelCause(ctx)
	defer t.gate.release(t)
	defer cancel(nil)
	t.gate.started(t, cancel)
	err := fn(runCtx)
	if err != nil && errors.Is(context.Cause(runCtx), errComputeYield) {
		return errComputeYield
	}
	return err
}

// SetBackground 改任务的类别：用户点进来等的正好是后台这一份时改成前台，等的人走了再改回后台。
func (t *ComputeTask) SetBackground(background bool) {
	if t.gate == nil {
		return
	}
	t.gate.mu.Lock()
	defer t.gate.mu.Unlock()
	t.background = background
	t.gate.preemptLocked()
}

// Queued 报告任务是否还在排队，以及前面在算什么。
func (t *ComputeTask) Queued() (queued bool, behind string) {
	if t.gate == nil {
		return false, ""
	}
	t.gate.mu.Lock()
	defer t.gate.mu.Unlock()
	if t.gate.running == nil || t.gate.running == t {
		return false, ""
	}
	return true, t.gate.running.label
}

func (g *computeGate) acquire(ctx context.Context, t *ComputeTask) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	t.granted = make(chan struct{})
	granted := t.granted
	g.waiting = append(g.waiting, t)
	g.grantLocked()
	g.preemptLocked()
	g.mu.Unlock()
	select {
	case <-granted:
		return nil
	case <-ctx.Done():
	}
	g.mu.Lock()
	if i := slices.Index(g.waiting, t); i >= 0 {
		g.waiting = slices.Delete(g.waiting, i, i+1)
		g.mu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ErrComputeBusy
		}
		return ctx.Err()
	}
	g.mu.Unlock()
	g.release(t) // 取消的同时刚好轮到：名额还回去
	return ctx.Err()
}

func (g *computeGate) started(t *ComputeTask, cancel context.CancelCauseFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t.cancel = cancel
	g.preemptLocked()
}

func (g *computeGate) release(t *ComputeTask) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t.cancel = nil
	g.running = nil
	g.grantLocked()
}

// grantLocked 在名额空着时交给下一个：先挑用户在等的，再挑后台任务，同类先来先得。
func (g *computeGate) grantLocked() {
	if g.running != nil || len(g.waiting) == 0 {
		return
	}
	i := max(0, slices.IndexFunc(g.waiting, func(t *ComputeTask) bool { return !t.background }))
	g.running = g.waiting[i]
	g.waiting = slices.Delete(g.waiting, i, i+1)
	close(g.running.granted)
}

// preemptLocked 在有用户排队、而正在算的是后台任务时打断后者。
func (g *computeGate) preemptLocked() {
	r := g.running
	if r == nil || !r.background || r.cancel == nil || r.yields >= computeMaxYields ||
		!slices.ContainsFunc(g.waiting, func(t *ComputeTask) bool { return !t.background }) {
		return
	}
	r.yields++
	r.cancel(errComputeYield)
	r.cancel = nil
}
