package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// 清单声明 maxConcurrency 大于 1 的插件：只起一个进程，同时处理多个请求，按 JSON-RPC 的 id 对应响应。
//
// 不用多起几个进程来并发：每个进程各有一套限速桶和缓存，等于把对上游的请求频率翻倍。
//
// 与独占一个进程的插件（processWorker.roundTrip）相比：
//   - 调用方取消或到期只放弃自己的那个请求，不结束进程——插件的缓存、限速状态和别人正在等的请求都还在；
//     放弃的请求仍占一个名额，直到插件答完；
//   - 单次调用超过 spec.Timeout、插件退出或输出不合协议时照旧结束进程，正在进行的请求一起返回错误。

var errPluginRestarting = errors.New("插件正在重启（停用、改配置或关闭）")

type processMux struct {
	w     *processWorker // 唯一的进程；只有持有 transition 的协程能启动或结束它
	slots chan struct{}  // 名额，容量为 maxConcurrency

	mu         sync.Mutex
	run        *muxRun        // 正在运行的进程；nil 表示没有
	transition *muxTransition // 正在启动或结束进程；其他调用等它完成
	nextID     int64
}

type muxTransition struct {
	done chan struct{}
	err  error // 启动失败的原因；因为调用方取消而没启动成时为 nil，由等的人自己再启动
}

type muxRun struct {
	stdin   io.Writer
	writeMu sync.Mutex
	pending map[int64]*muxCall // 由 processMux.mu 保护
}

type muxCall struct {
	reply chan muxReply // 容量 1
	timer *time.Timer
}

type muxReply struct {
	resp rpcResponse
	err  error
}

func newProcessMux(w *processWorker, concurrency int) *processMux {
	return &processMux{w: w, slots: make(chan struct{}, concurrency)}
}

// running 报告进程是否在运行（不启动它）。
func (m *processMux) running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run != nil
}

// ensure 返回正在运行的进程，没有就启动。调用方持有 Process.mu 的读锁。
func (m *processMux) ensure(ctx context.Context) (*muxRun, error) {
	for {
		m.mu.Lock()
		if m.run != nil {
			run := m.run
			m.mu.Unlock()
			return run, nil
		}
		if tr := m.transition; tr != nil {
			m.mu.Unlock()
			select {
			case <-tr.done:
				if tr.err != nil {
					return nil, tr.err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		tr := &muxTransition{done: make(chan struct{})}
		m.transition = tr
		m.mu.Unlock()

		m.w.launched = time.Time{}
		err := m.w.start(ctx)
		m.w.launched = time.Time{}
		var run *muxRun
		m.mu.Lock()
		if err == nil {
			run = &muxRun{stdin: m.w.stdin, pending: map[int64]*muxCall{}}
			m.run = run
			go m.demux(run, m.w.lines)
		} else if ctx.Err() == nil {
			tr.err = err
		}
		m.transition = nil
		m.mu.Unlock()
		close(tr.done)
		return run, err
	}
}

// call 发一个请求并等待响应。调用方持有 Process.mu 的读锁。
func (m *processMux) call(ctx context.Context, method string, params, result any) error {
	select {
	case m.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	return m.callInSlot(ctx, method, params, result)
}

// tryAcquire 有空名额时占一个并返回 true（之后用 callInSlot），名额满时立即返回 false。
func (m *processMux) tryAcquire() bool {
	select {
	case m.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// callInSlot 同 call，调用方已经占了一个名额；名额由这里归还。
func (m *processMux) callInSlot(ctx context.Context, method string, params, result any) error {
	run, err := m.ensure(ctx)
	if err != nil {
		<-m.slots
		return err
	}
	c := &muxCall{reply: make(chan muxReply, 1)}
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		m.mu.Unlock()
		<-m.slots
		return err
	}
	if m.run != run { // 拿到之后、登记之前进程没了
		m.mu.Unlock()
		<-m.slots
		return fmt.Errorf("插件进程在调用 %s 时退出", method)
	}
	run.pending[id] = c
	c.timer = time.AfterFunc(m.w.spec.Timeout, func() { m.expire(run, id, method) })
	m.mu.Unlock()
	// 大请求可能堵在管道写入，放到协程里写，调用方照样能按期返回。
	go func() {
		run.writeMu.Lock()
		_, err := run.stdin.Write(append(req, '\n'))
		run.writeMu.Unlock()
		if err != nil {
			m.kill(run, fmt.Errorf("写入插件失败（进程可能已退出）：%w", err))
		}
	}()
	select {
	case r := <-c.reply:
		if r.err != nil {
			return r.err
		}
		return r.resp.decode(method, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// finishLocked 先归还名额，确保调用方收到结果时已释放该请求的占用。调用方持有 mu，且已从 pending 里拿掉。
func (m *processMux) finishLocked(c *muxCall, r muxReply) {
	c.timer.Stop()
	<-m.slots
	c.reply <- r
}

// demux 读插件的输出，按 id 分发，直到进程退出。
func (m *processMux) demux(run *muxRun, lines <-chan []byte) {
	for line := range lines {
		var resp rpcResponse
		if err := json.Unmarshal(line, &resp); err != nil || resp.ID == nil {
			m.w.logStderr("[宿主] 忽略非协议输出：" + truncate(string(line), 200))
			continue
		}
		m.mu.Lock()
		c, ok := run.pending[*resp.ID]
		if ok {
			delete(run.pending, *resp.ID)
			m.finishLocked(c, muxReply{resp: resp})
		}
		m.mu.Unlock()
		if !ok {
			m.kill(run, fmt.Errorf("响应 id %d 没有对应的请求，已结束插件进程", *resp.ID))
			return
		}
	}
	m.kill(run, errors.New("插件进程在处理请求时退出"))
}

// expire 在请求 id 到了单次调用期限时结束进程。响应恰好在到期那一刻到达时，请求已经答完，进程是好的，不结束。
func (m *processMux) expire(run *muxRun, id int64, method string) {
	m.killIf(run, fmt.Errorf("调用 %s 超时（%v），已结束插件进程：%w", method, m.w.spec.Timeout, context.DeadlineExceeded),
		func() bool { return run.pending[id] != nil })
}

// kill 结束 run 对应的进程，正在进行的请求都返回 err。run 已经不是当前进程时什么都不做。
func (m *processMux) kill(run *muxRun, err error) { m.killIf(run, err, nil) }

// killIf 同 kill，但 cond（持有 mu 时调用，可为 nil）不成立时什么都不做。
func (m *processMux) killIf(run *muxRun, err error, cond func() bool) {
	m.mu.Lock()
	if m.run != run || (cond != nil && !cond()) {
		m.mu.Unlock()
		return
	}
	tr := &muxTransition{done: make(chan struct{})}
	m.run, m.transition = nil, tr
	for id, c := range run.pending {
		delete(run.pending, id)
		m.finishLocked(c, muxReply{err: err})
	}
	m.mu.Unlock()
	m.w.stop()
	m.mu.Lock()
	m.transition = nil
	m.mu.Unlock()
	close(tr.done)
}

// stop 结束进程（没在运行时什么都不做）。调用方持有 Process.mu 的写锁：此时没有等待中的调用，
// 只可能还有被放弃的请求，或进程正在因为超时、退出而收尾。
func (m *processMux) stop() {
	for {
		m.mu.Lock()
		run, tr := m.run, m.transition
		m.mu.Unlock()
		switch {
		case tr != nil:
			<-tr.done
		case run != nil:
			m.kill(run, errPluginRestarting)
		default:
			return
		}
	}
}
