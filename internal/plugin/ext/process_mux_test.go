package ext

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// TestHelperMuxProcess 不是真正的测试：扮演能同时处理多个请求的 v2 插件（响应可以乱序）。
func TestHelperMuxProcess(t *testing.T) {
	if os.Getenv("GO_EXT_MUX") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewScanner(os.Stdin)
	var out sync.Mutex
	mode := ""
	for in.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &req)
		reply := func(id int64, key string, v any) {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, key: v})
			out.Lock()
			defer out.Unlock()
			fmt.Println(string(b))
		}
		switch req.Method {
		case "initialize":
			var p struct{ Config map[string]string }
			_ = json.Unmarshal(req.Params, &p)
			mode = p.Config["mode"]
			reply(req.ID, "result", map[string]any{"protocolVersion": 2})
		case "sleep":
			go func() {
				var d time.Duration
				_ = json.Unmarshal(req.Params, &d)
				fmt.Fprintln(os.Stderr, "probe started", d)
				time.Sleep(d)
				reply(req.ID, "result", map[string]any{"pid": os.Getpid(), "mode": mode})
			}()
		case "fail":
			reply(req.ID, "error", map[string]any{"code": -32000, "message": "bad"})
		case "crash":
			os.Exit(3)
		case "bogus":
			reply(987654, "result", map[string]any{})
		case "deaf": // 不再读标准输入，进程还在：之后的写入会失败
			_ = os.Stdin.Close()
			reply(req.ID, "result", map[string]any{})
			time.Sleep(20 * time.Second)
		case "health.check":
			reply(req.ID, "result", map[string]any{"status": "ok"})
		case "shutdown":
			reply(req.ID, "result", map[string]any{})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

type sleepResult struct {
	PID  int    `json:"pid"`
	Mode string `json:"mode"`
}

func muxPlugin(t *testing.T, concurrency string, timeout time.Duration) *Process {
	t.Helper()
	spec := helperSpec(t, `{"name":"mux","kind":"strategy","version":"1","protocolVersion":2`+concurrency+`}`, timeout)
	spec.Command = []string{os.Args[0], "-test.run=^TestHelperMuxProcess$"}
	spec.Env = []string{"GO_EXT_MUX=1"}
	p, err := Load(spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func callSleep(t *testing.T, p *Process, d time.Duration) sleepResult {
	t.Helper()
	var r sleepResult
	if err := p.Call(t.Context(), "sleep", d, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// 一个请求在等上游时，别的请求不排队：同一个进程里同时处理，响应乱序也能对上。
func TestMuxServesOthersWhileOneIsSlow(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":4`, 20*time.Second)
	pid := callSleep(t, p, 0).PID
	slow := make(chan error, 1)
	go func() { slow <- p.Call(t.Context(), "sleep", 3*time.Second, nil) }()
	waitForProbeStarts(t, p, 3*time.Second, 1)
	start := time.Now()
	for range 5 {
		if got := callSleep(t, p, time.Millisecond).PID; got != pid {
			t.Fatalf("应在同一个进程里处理：%d / %d", got, pid)
		}
	}
	var re *rpcError
	if err := p.Call(t.Context(), "fail", nil, nil); !errors.As(err, &re) || re.Message != "bad" {
		t.Fatalf("业务错误应原样返回：%v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("快请求被慢请求挡住了：%v", d)
	}
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
	if st := p.Status(); st.Workers != 1 || st.PID != pid || st.Starts != 1 {
		t.Fatalf("始终只有一个进程：%+v", st)
	}
}

// 没有声明 maxConcurrency 的插件（现有插件）照旧一次只处理一个。
func TestWithoutMaxConcurrencyStaysSerial(t *testing.T) {
	p := muxPlugin(t, "", 20*time.Second)
	callSleep(t, p, 0)
	slow := make(chan error, 1)
	go func() { slow <- p.Call(t.Context(), "sleep", 300*time.Millisecond, nil) }()
	waitForProbeStarts(t, p, 300*time.Millisecond, 1)
	callSleep(t, p, time.Millisecond)
	select {
	case err := <-slow:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("旧插件不应并发处理")
	}
}

// 用户切走页面取消了请求：不结束插件进程（缓存、限速状态、别人的请求都还在），也不当成插件出错。
func TestMuxCallerCancelKeepsProcess(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	pid := callSleep(t, p, 0).PID
	other := make(chan sleepResult, 1)
	go func() {
		var r sleepResult
		_ = p.Call(t.Context(), "sleep", 500*time.Millisecond, &r)
		other <- r
	}()
	waitForProbeStarts(t, p, 500*time.Millisecond, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := p.Call(ctx, "sleep", 400*time.Millisecond, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("到期应马上返回：%v", err)
	}
	if r := <-other; r.PID != pid {
		t.Fatalf("别人的请求应照常完成：%+v", r)
	}
	for range 4 { // 放弃的请求答完后名额要还回来
		if got := callSleep(t, p, 0).PID; got != pid {
			t.Fatalf("取消不应重启插件：%d → %d", pid, got)
		}
	}
	if st := p.Status(); st.LastError != "" || st.Starts != 1 {
		t.Fatalf("取消不算插件出错：%+v", st)
	}
}

// 超时、崩溃、对不上号的响应：结束进程，正在进行的请求都报错，下次调用重新启动。
func TestMuxProcessFailureFailsAllAndRestarts(t *testing.T) {
	for _, c := range []struct{ method, want string }{
		{"hang", "超时"}, {"crash", "退出"}, {"bogus", "没有对应的请求"},
	} {
		t.Run(c.method, func(t *testing.T) {
			p := muxPlugin(t, `,"maxConcurrency":4`, 1500*time.Millisecond)
			pid := callSleep(t, p, 0).PID
			other := make(chan error, 1)
			go func() { other <- p.Call(t.Context(), "sleep", 10*time.Second, nil) }()
			waitForProbeStarts(t, p, 10*time.Second, 1)
			if c.method == "hang" { // 插件一直不答：按单次调用期限结束
				if err := <-other; err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%v", err)
				}
			} else {
				if err := p.Call(t.Context(), c.method, nil, nil); err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%v", err)
				}
				if err := <-other; err == nil {
					t.Fatal("进程没了，正在进行的请求也应报错")
				}
			}
			if st := p.Status(); !strings.Contains(st.LastError, c.want) {
				t.Fatalf("应记下进程级错误：%+v", st)
			}
			if got := callSleep(t, p, 0).PID; got == pid || got == 0 {
				t.Fatalf("应换成新进程：%d → %d", pid, got)
			}
		})
	}
}

// 改配置后用新配置重启；停用后直接返回 ErrDisabled；没在运行时健康检查不启动进程。
func TestMuxConfigDisableAndHealth(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":4`, 20*time.Second)
	if _, ok := p.CheckHealth(t.Context()); ok || p.Status().Running {
		t.Fatal("没运行过的插件不应被健康检查启动")
	}
	first := callSleep(t, p, 0)
	if st, ok := p.CheckHealth(t.Context()); !ok || st.Status != HealthOK {
		t.Fatalf("健康检查：%+v %v", st, ok)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	_ = p.Call(ctx, "sleep", 5*time.Second, nil) // 留一个被放弃的请求，改配置不能等它
	cancel()
	start := time.Now()
	p.SetConfig(map[string]string{"mode": "reloaded"})
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("改配置在等被放弃的请求：%v", d)
	}
	if _, ok := p.CheckHealth(t.Context()); ok {
		t.Fatal("改配置后还没重新启动，不应检查")
	}
	if r := callSleep(t, p, 0); r.Mode != "reloaded" || r.PID == first.PID {
		t.Fatalf("应以新配置重启：%+v", r)
	}
	p.SetEnabled(false)
	if err := p.Call(t.Context(), "sleep", 0, nil); !errors.Is(err, ErrDisabled) || p.Status().Running {
		t.Fatalf("停用后：%v %+v", err, p.Status())
	}
	p.SetEnabled(true)
	callSleep(t, p, 0)
}

// 很多调用同时来、又不断有人取消：名额不泄漏，结果都对得上（CI 里带 -race 跑）。
func TestMuxManyCallersWithCancels(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":4`, 20*time.Second)
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			ctx, cancel := t.Context(), context.CancelFunc(func() {})
			if i%3 == 0 {
				ctx, cancel = context.WithTimeout(ctx, time.Duration(i)*time.Millisecond)
			}
			defer cancel()
			var r sleepResult
			if err := p.Call(ctx, "sleep", 5*time.Millisecond, &r); err != nil && ctx.Err() == nil {
				t.Errorf("第 %d 个：%v", i, err)
			}
		})
	}
	wg.Wait()
	callSleep(t, p, 0)
	deadline := time.Now().Add(2 * time.Second)
	for len(p.mux.slots) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(p.mux.slots); n != 0 {
		t.Fatalf("还有 %d 个名额没归还", n)
	}
}

// 响应恰好在到期那一刻到达：请求已经答完，超时回调晚一步执行时不能把正常的进程结束掉。
func TestMuxLateTimeoutKeepsProcess(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	pid := callSleep(t, p, 0).PID
	p.mux.mu.Lock()
	run, id := p.mux.run, p.mux.nextID
	p.mux.mu.Unlock()
	p.mux.expire(run, id, "sleep")
	if got := callSleep(t, p, 0).PID; got != pid {
		t.Fatalf("已答完的请求不应再触发超时：%d → %d", pid, got)
	}
}

// 名额占满时跳过健康检查：不排队，不把上一次的结果改成失败。
func TestMuxHealthSkippedWhenFull(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	callSleep(t, p, 0)
	if st, ok := p.CheckHealth(t.Context()); !ok || st.Status != HealthOK {
		t.Fatalf("空闲时应检查：%+v %v", st, ok)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { _ = p.Call(t.Context(), "sleep", time.Second, nil) })
	}
	waitForProbeStarts(t, p, time.Second, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if st, ok := p.CheckHealth(ctx); ok || st.Status != HealthOK || st.Error != "" {
		t.Fatalf("名额满时应跳过并保留上次结果：%+v %v", st, ok)
	}
	wg.Wait()
	if _, ok := p.CheckHealth(t.Context()); !ok {
		t.Fatal("空出来以后应照常检查")
	}
}

// pool_size 大于 1 时 maxConcurrency 不生效：要留一行说明。
func TestMuxIgnoredWithPoolSizeIsLogged(t *testing.T) {
	spec := helperSpec(t, `{"name":"mux","kind":"strategy","version":"1","protocolVersion":2,"maxConcurrency":4}`, time.Second)
	spec.PoolSize = 2
	p, err := Load(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(p.Status().Stderr, "\n"); p.mux != nil || !strings.Contains(out, "maxConcurrency 4 不生效") {
		t.Fatalf("应走进程池并写明原因：%q", out)
	}
}

// 有调用在执行、有调用在排队时改配置：它们都照常完成，之后的调用用新配置的新进程。
func TestMuxSetConfigWaitsForQueuedCalls(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	old := callSleep(t, p, 0)
	results := make(chan sleepResult, 6)
	for range 6 { // 2 个执行，4 个排队
		go func() {
			var r sleepResult
			if err := p.Call(t.Context(), "sleep", 200*time.Millisecond, &r); err != nil {
				t.Errorf("改配置不应打断已经来的调用：%v", err)
			}
			results <- r
		}()
	}
	waitForProbeStarts(t, p, 200*time.Millisecond, 2)
	time.Sleep(50 * time.Millisecond) // 让其余 4 个排上队
	p.SetConfig(map[string]string{"mode": "reloaded"})
	for range 6 {
		if r := <-results; r.PID != old.PID || r.Mode != "" {
			t.Errorf("排在改配置之前的调用应由旧进程答：%+v", r)
		}
	}
	if r := callSleep(t, p, 0); r.PID == old.PID || r.Mode != "reloaded" {
		t.Fatalf("之后应换成新配置的进程：%+v", r)
	}
	if n := len(p.mux.slots); n != 0 {
		t.Fatalf("名额没归还：%d", n)
	}
}

// Close：等正在执行的调用完成；被放弃的请求占满名额时也不会一直等。
func TestMuxClose(t *testing.T) {
	p := muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	callSleep(t, p, 0)
	running := make(chan error, 1)
	go func() { running <- p.Call(t.Context(), "sleep", 300*time.Millisecond, nil) }()
	waitForProbeStarts(t, p, 300*time.Millisecond, 1)
	p.Close()
	if err := <-running; err != nil {
		t.Fatalf("关闭应等执行中的调用完成：%v", err)
	}
	if st := p.Status(); st.Running || len(p.mux.slots) != 0 {
		t.Fatalf("关闭后：%+v，名额 %d", st, len(p.mux.slots))
	}

	p = muxPlugin(t, `,"maxConcurrency":2`, 20*time.Second)
	callSleep(t, p, 0)
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		_ = p.Call(ctx, "sleep", 15*time.Second, nil)
		cancel()
	}
	start := time.Now()
	p.Close()
	if d := time.Since(start); d > 6*time.Second || p.Status().Running || len(p.mux.slots) != 0 {
		t.Fatalf("被放弃的请求不应拖住关闭：%v，%+v", d, p.Status())
	}
}

// 插件不再读标准输入：写入失败时结束进程，正在进行的请求一起报错，下次调用重新启动。
func TestMuxWriteFailureRestarts(t *testing.T) {
	// 用无缓冲通道把完成流程停在交付结果处，检查此时下一个调用已能取得名额。
	synctest.Test(t, func(t *testing.T) {
		m := newProcessMux(nil, 1)
		m.tryAcquire()
		c := &muxCall{reply: make(chan muxReply), timer: time.NewTimer(time.Hour)}
		go func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.finishLocked(c, muxReply{})
		}()
		synctest.Wait()
		if !m.tryAcquire() {
			t.Error("交付结果前应先归还名额")
		}
		<-c.reply
	})

	p := muxPlugin(t, `,"maxConcurrency":4`, 20*time.Second)
	pid := callSleep(t, p, 0).PID
	other := make(chan error, 1)
	go func() { other <- p.Call(t.Context(), "sleep", 10*time.Second, nil) }()
	waitForProbeStarts(t, p, 10*time.Second, 1)
	if err := p.Call(t.Context(), "deaf", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Call(t.Context(), "sleep", 0, nil); err == nil || !strings.Contains(err.Error(), "写入插件失败") {
		t.Fatalf("应报写入失败：%v", err)
	}
	if err := <-other; err == nil {
		t.Fatal("正在进行的请求也应报错")
	}
	if got := callSleep(t, p, 0).PID; got == pid || len(p.mux.slots) != 0 {
		t.Fatalf("应换成新进程并归还名额：%d → %d，名额 %d", pid, got, len(p.mux.slots))
	}
}
