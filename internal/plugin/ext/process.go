// Package ext 是外部进程插件的宿主：插件是独立程序（任意语言），通过标准输入输出上按行分隔的
// JSON-RPC 2.0 通信（协议见 docs/plugin-protocol.md）。核心负责启动、超时、重启与隔离：
//   - 懒启动：第一次调用时启动进程，并发送 initialize（下发配置）；
//   - 每个进程同一时间只处理一个请求（清单声明 maxConcurrency 的除外，见 process_mux.go）；调用超时即结束进程，下次调用时重启；
//   - 结束插件时连同它派生的子孙进程一起结束（Unix 进程组 / Windows Job Object）；
//   - 10 分钟内最多启动 5 次，超过后暂停调用，避免崩溃循环；调用方主动取消导致的结束与重启不计数；
//   - 插件的 stderr 保留最近 50 行，供管理页查看；返回的数据一律按不可信输入校验。
//
// 可执行文件与参数来自配置（旧版 config.yaml 导入或数据库）以及插件市场（internal/plugin/market）：
// 管理员可在 Web 上添加插件源并安装插件，安装时由插件清单决定启动命令。
// 启动插件等同于执行任意命令，插件源与插件安装都必须按高危操作对待。
package ext

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/plugin"
)

// ProtocolVersion 是发给 v1 插件的协议版本（清单没写 protocolVersion 的插件照旧收到 protocol: 1）。
// 清单写了 protocolVersion: 2 的插件收到 protocol: 2 与 hostVersion，见 negotiate。
const ProtocolVersion = plugin.ProtocolV1

const (
	maxLine        = 32 << 20 // 单条消息上限 32MB
	stderrLines    = 50
	restartWindow  = 10 * time.Minute
	restartLimit   = 5
	defaultTimeout = 60 * time.Second
)

// Spec 是外部插件的进程配置。
type Spec struct {
	Dir        string        // 插件目录（含 plugin.json），也是进程的工作目录
	Command    []string      // 可执行文件与参数
	Timeout    time.Duration // 单次调用超时，0 为 60 秒
	Env        []string      // 额外环境变量（KEY=VALUE）
	PoolSize   int           // 最大并发进程数，0 使用宿主默认值
	ExpectedID string        // 安装记录指定的插件 ID，非空时必须与清单一致
}

// Process 是一个外部插件及其按需启动的进程池。
type Process struct {
	spec     Spec
	manifest plugin.Manifest
	workers  []*processWorker
	mux      *processMux // 清单声明能同时处理多个请求时非空：只有一个进程，不走下面的借还

	mu       sync.RWMutex // 让配置、启停和关闭在所有执行中的请求结束后统一生效
	config   map[string]string
	disabled bool

	idleMu    sync.Mutex
	idle      []*processWorker
	available chan struct{}

	infoMu sync.Mutex // 管理页查询不等待执行中的请求
	info   Status
	stderr []string

	// 协议 v2：握手协商结果与标准错误码引起的冷却状态（见 protocol.go），由 guardMu 保护。
	guardMu sync.Mutex
	nego    negotiated
	guard   guardState
	health  healthState
	secrets map[string]string // 密钥配置值，用于从状态文字里抹掉
}

// 每个 worker 独占一套 stdio；借出时只能处理一个请求。
type processWorker struct {
	*Process
	cmd         *exec.Cmd
	group       *processGroup // 插件及其子孙进程（Unix 进程组 / Windows Job Object），结束时整组清理
	stdin       io.WriteCloser
	closeOutput func()
	lines       chan []byte
	done        chan struct{}
	exited      chan struct{}
	nextID      int64

	// launched 是本次调用拉起进程时记入 starts 的时间戳（进程已在运行则为零值）。
	// 只由借出该 worker 的调用方读写。
	launched time.Time

	// 由 Process.infoMu 保护，同时用于状态查询与重启熔断。
	pid    int
	starts []time.Time
	// freeRestart：上一个进程因调用方主动取消被结束，下一次启动不计入熔断（由 infoMu 保护）。
	freeRestart bool
}

// stopWaitTimeout 是结束进程后等待管道读完、进程回收的上限。
// Windows 下插件派生的孙子进程会继承 stdout/stderr 句柄，杀掉插件后管道仍不会 EOF，
// 无上限等待会让持有 worker 的调用（以及 SetConfig/Close）永久卡住。
var stopWaitTimeout = 3 * time.Second

// Load 读取并校验插件目录下的 plugin.json（不启动进程）。
func Load(spec Spec) (*Process, error) {
	return load(spec, 1)
}

func load(spec Spec, sourcePoolSize int) (*Process, error) {
	if len(spec.Command) == 0 {
		return nil, errors.New("插件未配置 command")
	}
	b, err := os.ReadFile(filepath.Join(spec.Dir, "plugin.json"))
	if err != nil {
		return nil, fmt.Errorf("读取插件清单：%w", err)
	}
	var m plugin.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("插件清单格式错误：%w", err)
	}
	m.Builtin = false
	if m.Label == "" {
		m.Label = m.Name
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("插件清单 %s：%w", spec.Dir, err)
	}
	if spec.ExpectedID != "" && m.ID() != spec.ExpectedID {
		return nil, fmt.Errorf("插件清单 ID %q 与安装记录 %q 不一致", m.ID(), spec.ExpectedID)
	}
	if spec.Timeout <= 0 {
		spec.Timeout = defaultTimeout
	}
	if spec.PoolSize <= 0 {
		spec.PoolSize = 1
		if m.Kind == plugin.KindStock || m.Kind == plugin.KindCrypto {
			spec.PoolSize = sourcePoolSize
		}
	}
	p := &Process{spec: spec, manifest: m, available: make(chan struct{})}
	for range spec.PoolSize {
		p.workers = append(p.workers, &processWorker{Process: p})
	}
	p.idle = append(p.idle, p.workers...)
	if n := m.Concurrency(); n > 1 {
		if spec.PoolSize == 1 {
			p.mux = newProcessMux(p.workers[0], n)
		} else {
			msg := fmt.Sprintf("pool_size 设为 %d，清单的 maxConcurrency %d 不生效：每个进程一次只处理一个请求", spec.PoolSize, n)
			log.Printf("插件 %s：%s", m.Name, msg)
			p.logStderr("[宿主] " + msg)
		}
	}
	return p, nil
}

func (p *Process) Manifest() plugin.Manifest { return p.manifest }

// SetConfig 设置下发给插件的配置；进程已运行时下次调用前重启以生效。
func (p *Process) SetConfig(cfg map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setConfigLocked(maps.Clone(cfg))
}

// SetHTTPProxy 只更新宿主下发的代理，不覆盖同时修改的其他设置。下次请求重新握手。
func (p *Process) SetHTTPProxy(addr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.config["_http_proxy"] == addr {
		return
	}
	cfg := maps.Clone(p.config)
	if cfg == nil {
		cfg = map[string]string{}
	}
	if addr == "" {
		delete(cfg, "_http_proxy")
	} else {
		cfg["_http_proxy"] = addr
	}
	p.setConfigLocked(cfg)
}

func (p *Process) setConfigLocked(cfg map[string]string) {
	p.config = cfg
	p.resetProtocolState(cfg) // 改了配置（如填了 Key）：清掉“未配置 / 未授权 / 冷却”与协商结果，下次调用重新握手
	p.infoMu.Lock()
	for _, worker := range p.workers {
		worker.starts = nil // 主动重启不计入崩溃重启次数
	}
	p.infoMu.Unlock()
	p.stopAll()
}

// stopAll 结束全部进程。调用方持有 mu 的写锁。
func (p *Process) stopAll() {
	if p.mux != nil {
		p.mux.stop()
		return
	}
	for _, worker := range p.workers {
		worker.stop()
	}
}

// Call 调用插件方法，result 为 nil 时忽略返回值。业务错误（插件返回 error）不会导致重启。
// 协商为 v2 的插件按标准错误码处理：冷却期内直接返回错误，上游不可用时退避重试（见 protocol.go）。
func (p *Process) Call(ctx context.Context, method string, params, result any) error {
	return p.callScoped(ctx, method, method, params, result)
}

// callOnce 借一个 worker 发一次请求，不做 v2 错误码处理。
func (p *Process) callOnce(ctx context.Context, method string, params, result any) error {
	var worker *processWorker
	if p.mux == nil {
		var err error
		if worker, err = p.borrow(ctx); err != nil {
			return err
		}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var err error
	switch {
	case worker != nil:
		defer p.release(worker)
		err = worker.call(ctx, method, params, result)
	case p.disabled:
		err = ErrDisabled
	default:
		err = p.mux.call(ctx, method, params, result)
	}
	var re *rpcError
	switch {
	case err == nil || errors.As(err, &re):
		// 插件正常应答（含业务错误）：进程已恢复，清掉之前的进程级错误（v5 终审 P1-1）。
		p.clearLastError()
	case callerGone(ctx, err):
		// 调用方取消或调用方自己的期限到了（例如切页时浏览器取消请求）：不是插件出错，不记 LastError。
	default:
		p.setInfo(func(s *Status) { s.LastError, s.LastErrorAt = err.Error(), clock().UTC().Format(time.RFC3339) })
	}
	if re != nil {
		// 插件返回的错误文字会进同步状态、交叉核对结果、宿主日志和接口响应：先抹掉密钥配置值（T3 排查补上）。
		p.guardMu.Lock()
		re.Message = p.scrub(re.Message)
		p.guardMu.Unlock()
	}
	return err
}

// callerGone 判断这次失败是否只是因为调用方的 ctx 已经结束（取消或调用方期限到）。
// 插件自身超时返回的错误也包着 context.DeadlineExceeded（来自宿主内部的计时），但那时调用方的 ctx 还没结束，照常记错。
func callerGone(ctx context.Context, err error) bool {
	cerr := ctx.Err()
	return cerr != nil && errors.Is(err, cerr)
}

// clearLastError 在插件正常应答后清掉最近一次进程级错误。
func (p *Process) clearLastError() {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	if p.info.LastError != "" {
		p.info.LastError, p.info.LastErrorAt = "", ""
	}
}

func (p *Process) borrow(ctx context.Context) (*processWorker, error) {
	for ctx.Err() == nil {
		p.idleMu.Lock()
		if n := len(p.idle); n > 0 {
			worker := p.idle[n-1]
			p.idle = p.idle[:n-1]
			p.idleMu.Unlock()
			return worker, nil
		}
		available := p.available
		p.idleMu.Unlock()
		select {
		case <-available:
		case <-ctx.Done():
		}
	}
	return nil, ctx.Err()
}

func (p *Process) release(worker *processWorker) {
	p.idleMu.Lock()
	defer p.idleMu.Unlock()
	if len(p.idle) == 0 {
		close(p.available)
		p.available = make(chan struct{})
	}
	p.idle = append(p.idle, worker)
	if worker.cmd == nil {
		// 已停止的 worker 放回队底，顺序请求优先复用仍可用的进程。
		copy(p.idle[1:], p.idle[:len(p.idle)-1])
		p.idle[0] = worker
	}
}

// ErrDisabled 表示插件已在 Web 上停用。
var ErrDisabled = errors.New("插件已停用")

// SetEnabled 启用或停用插件；停用时结束进程，之后的调用直接返回 ErrDisabled（指标路由会回退到下一个来源）。
func (p *Process) SetEnabled(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled = !on
	if !on {
		p.stopAll()
	}
	p.setInfo(func(s *Status) { s.Disabled = !on })
}

// Disabled 报告插件是否已在 Web 上停用（停用后调用都返回 ErrDisabled）。读状态快照（infoMu），
// 不碰 p.mu：启停时 p.mu 要等执行中的请求结束，按市场找数据源的每个请求都会问这里，不能被它卡住。
func (p *Process) Disabled() bool {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	return p.info.Disabled
}

// Config 返回当前下发给插件的配置。
func (p *Process) Config() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.config)
}

func (p *processWorker) call(ctx context.Context, method string, params, result any) error {
	if p.disabled {
		return ErrDisabled
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p.launched = time.Time{}
	defer func() { p.launched = time.Time{} }()
	if p.cmd == nil {
		if err := p.start(ctx); err != nil {
			return err
		}
	}
	return p.roundTrip(ctx, method, params, result)
}

func pluginEnvironment(declared, explicit []string) []string {
	allowed := make(map[string]bool, len(declared))
	for _, name := range declared {
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		allowed[name] = true
	}
	env := []string{"PYTHONIOENCODING=utf-8", "PYTHONUNBUFFERED=1"}
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		upper := strings.ToUpper(name)
		if allowedRuntimeEnv(upper) {
			env = append(env, item)
			continue
		}
		if allowed[key] {
			env = append(env, item)
		}
	}
	return append(env, explicit...)
}

func allowedRuntimeEnv(name string) bool {
	if strings.HasPrefix(name, "PYTHON") || strings.HasPrefix(name, "LC_") {
		return true
	}
	switch name {
	case "PATH", "SYSTEMROOT", "TEMP", "TMP", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
		return true
	}
	if runtime.GOOS != "windows" {
		return name == "HOME" || name == "LANG" || name == "TZ" || name == "SSL_CERT_FILE" || name == "SSL_CERT_DIR"
	}
	switch name {
	case "USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE", "HOMEPATH", "COMSPEC", "PATHEXT", "WINDIR", "SYSTEMDRIVE", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE":
		return true
	}
	return false
}

func (p *processWorker) start(ctx context.Context) error {
	if err := p.recordStart(); err != nil {
		return err
	}

	cmd := exec.Command(p.spec.Command[0], p.spec.Command[1:]...)
	cmd.Dir = p.spec.Dir
	cmd.Env = pluginEnvironment(p.manifest.Env, p.spec.Env)
	cmd.WaitDelay = 2 * time.Second
	prepareProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动插件 %s：%w", p.manifest.Name, err)
	}
	group, err := attachProcessGroup(cmd)
	if err != nil {
		p.logStderr("[宿主] 无法建立进程组，结束插件时只能结束主进程：" + err.Error())
	}
	p.group = group
	lines, done := make(chan []byte, 1), make(chan struct{})
	var readers sync.WaitGroup // 管道读完之后才能 Wait（os/exec 的要求）
	readers.Add(2)
	go func() {
		defer readers.Done()
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		for sc.Scan() {
			select {
			case lines <- append([]byte(nil), sc.Bytes()...):
			case <-done:
				return
			}
		}
		if err := sc.Err(); err != nil {
			select {
			case <-done:
			default:
				p.logStderr("[宿主] 读取插件输出失败：" + err.Error())
			}
		}
	}()
	go func() {
		defer readers.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 4<<10), 1<<20)
		for sc.Scan() {
			p.logStderr(sc.Text())
		}
	}()
	exited := make(chan struct{})
	pid := cmd.Process.Pid
	p.setPID(pid)
	go func() {
		readers.Wait()
		_ = cmd.Wait()
		p.clearPID(pid)
		close(exited)
	}()
	p.cmd, p.stdin = cmd, stdin
	p.closeOutput = func() {
		_ = stdout.Close()
		_ = stderr.Close()
	}
	p.lines, p.done, p.exited = lines, done, exited
	if err := p.initialize(ctx); err != nil {
		p.stop()
		return fmt.Errorf("插件 %s 初始化失败：%w", p.manifest.Name, err)
	}
	return nil
}

func (p *processWorker) recordStart() error {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	now := time.Now()
	recent := p.starts[:0]
	for _, started := range p.starts {
		if now.Sub(started) < restartWindow {
			recent = append(recent, started)
		}
	}
	p.starts = recent
	if len(recent) >= restartLimit {
		return fmt.Errorf("插件 %s 在 %v 内已启动 %d 次，暂停调用（检查插件日志）", p.manifest.Name, restartWindow, restartLimit)
	}
	if p.freeRestart {
		// 上一个进程是调用方主动取消时由宿主结束的，不是插件崩溃：这次重启不计数。
		p.freeRestart = false
		return nil
	}
	p.starts = append(recent, now)
	p.launched = now
	return nil
}

// refundLaunch 撤销本次调用拉起进程时记下的启动次数：调用方主动取消（如浏览器切换页面）
// 导致的结束不是插件崩溃。只撤销本次调用自己记下的那一条，不动历史上的崩溃重启记录。
func (p *processWorker) refundLaunch() {
	if p.launched.IsZero() {
		return
	}
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	if i := slices.Index(p.starts, p.launched); i >= 0 {
		p.starts = slices.Delete(p.starts, i, i+1)
	}
	p.launched = time.Time{}
}

// cancelledByCaller 记录一次调用方主动取消：本次调用拉起的启动记录撤销；进程原本就在运行时，
// 由于宿主要结束它，下一次重启不计入熔断。插件自身超时、崩溃或协议错误仍照常计数。
func (p *processWorker) cancelledByCaller() {
	if !p.launched.IsZero() {
		p.refundLaunch()
		return
	}
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	p.freeRestart = true
}

func (p *processWorker) setPID(pid int) {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	p.pid = pid
}

// clearPID 只清除仍是该进程的 PID：超时放弃等待后 worker 可能已拉起替代进程。
func (p *processWorker) clearPID(pid int) {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	if p.pid == pid {
		p.pid = 0
	}
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// roundTrip 发送一个请求并等待对应的响应；超时、进程退出或协议错误时结束进程。
func (p *processWorker) roundTrip(ctx context.Context, method string, params, result any) error {
	p.nextID++
	id := p.nextID
	req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	procCtx, cancel := context.WithTimeout(context.Background(), p.spec.Timeout)
	defer cancel()
	// 大请求也可能堵在管道写入，调用超时需要覆盖写入和读取。
	written := make(chan error, 1)
	stdin := p.stdin
	go func() {
		_, err := stdin.Write(append(req, '\n'))
		written <- err
	}()
	for {
		select {
		case err := <-written:
			if err != nil {
				p.stop()
				return fmt.Errorf("写入插件失败（进程可能已退出）：%w", err)
			}
			written = nil
		case <-ctx.Done():
			// 调用方主动取消（不是插件超时）不计入重启熔断。
			if procCtx.Err() == nil {
				p.cancelledByCaller()
			}
			p.stop()
			return ctx.Err()
		case <-procCtx.Done():
			p.stop()
			return fmt.Errorf("调用 %s 超时（%v），已结束插件进程：%w", method, p.spec.Timeout, procCtx.Err())
		case line, ok := <-p.lines:
			if !ok {
				p.stop()
				return fmt.Errorf("插件进程在调用 %s 时退出", method)
			}
			var resp rpcResponse
			if err := json.Unmarshal(line, &resp); err != nil || resp.ID == nil {
				p.logStderr("[宿主] 忽略非协议输出：" + truncate(string(line), 200)) // 插件误把日志打到了 stdout
				continue
			}
			if *resp.ID != id {
				p.stop()
				return fmt.Errorf("响应 id %d 与请求 %d 不匹配，已结束插件进程", *resp.ID, id)
			}
			return resp.decode(method, result)
		}
	}
}

// rpcResponse 是插件的一条响应。
type rpcResponse struct {
	ID     *int64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// decode 把响应交给调用方：业务错误原样返回，结果解析到 result（nil 时忽略）。
func (r *rpcResponse) decode(method string, result any) error {
	if r.Error != nil {
		return r.Error
	}
	if raw, ok := result.(*json.RawMessage); ok {
		*raw = append(json.RawMessage(nil), r.Result...) // 原样交给调用方解析（v2 握手回包可能为空）
		return nil
	}
	if result != nil {
		if err := json.Unmarshal(r.Result, result); err != nil {
			return fmt.Errorf("%s 返回格式错误：%w", method, err)
		}
	}
	return nil
}

func (p *processWorker) stop() {
	if p.cmd == nil {
		return
	}
	close(p.done)
	p.group.kill() // 先结束整组（含插件派生的子孙进程），再兜底结束主进程
	_ = p.cmd.Process.Kill()
	p.closeOutput()
	_ = p.stdin.Close()
	// 确认回收进程后才允许启动替代进程或替换可执行文件；但设上限，避免被孙子进程持有的管道句柄卡死。
	timer := time.NewTimer(stopWaitTimeout)
	select {
	case <-p.exited:
		timer.Stop()
	case <-timer.C:
		pid := p.cmd.Process.Pid
		p.clearPID(pid)
		p.logStderr(fmt.Sprintf("[宿主] 插件进程 %d 已结束，但 %v 内输出管道未关闭（可能被其派生的子进程继承），不再等待", pid, stopWaitTimeout))
	}
	p.group.release()
	p.cmd, p.stdin, p.closeOutput, p.group = nil, nil, nil, nil
	p.lines, p.done, p.exited = nil, nil, nil
}

func (p *Process) setInfo(f func(*Status)) {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	f(&p.info)
}

// Close 结束插件进程（先礼貌地发送 shutdown）。
func (p *Process) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if p.mux != nil {
		if p.mux.running() {
			_ = p.mux.call(ctx, "shutdown", nil, nil)
		}
		p.mux.stop()
		return
	}
	var pending sync.WaitGroup
	for _, worker := range p.workers {
		if worker.cmd == nil {
			continue
		}
		pending.Go(func() {
			_ = worker.roundTrip(ctx, "shutdown", nil, nil)
			worker.stop()
		})
	}
	pending.Wait()
}

func (p *Process) logStderr(line string) {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	p.stderr = append(p.stderr, truncate(line, 500))
	if len(p.stderr) > stderrLines {
		p.stderr = p.stderr[len(p.stderr)-stderrLines:]
	}
}

// Status 是插件进程的运行状态。
type Status struct {
	Running     bool     `json:"running"`
	Workers     int      `json:"workers"` // 当前活跃的子进程数
	PoolSize    int      `json:"poolSize"`
	Disabled    bool     `json:"disabled"`
	PID         int      `json:"pid,omitempty"`
	Starts      int      `json:"starts"`                // 最近 10 分钟内的启动次数
	LastError   string   `json:"lastError,omitempty"`   // 最近一次进程级错误（超时、崩溃、协议错误、启动失败）；调用方取消不记，插件之后正常应答即清空
	LastErrorAt string   `json:"lastErrorAt,omitempty"` // LastError 的时间（RFC3339，UTC）
	Stderr      []string `json:"stderr"`
	Command     []string `json:"command"`
	Dir         string   `json:"dir"`

	// 协议 v2（插件从未启动过时 Protocol 为 0）。
	Protocol       int          `json:"protocol,omitempty"`       // 协商后的协议版本
	Capabilities   []string     `json:"capabilities,omitempty"`   // 协商后的能力
	Markets        []string     `json:"markets,omitempty"`        // 协商后的市场
	NotConfigured  string       `json:"notConfigured,omitempty"`  // 插件报告“未配置”时的说明（-32001）
	Unauthorized   []string     `json:"unauthorized,omitempty"`   // 未获授权的能力或数据集（-32002，24 小时后再试）
	CooldownUntil  string       `json:"cooldownUntil,omitempty"`  // 限流或上游不可用导致的冷却到期时间（RFC3339）
	CooldownReason string       `json:"cooldownReason,omitempty"` // 冷却原因
	Health         *HealthState `json:"health,omitempty"`         // 最近一次 health.check
}

func (p *Process) Status() Status {
	p.infoMu.Lock()
	defer p.infoMu.Unlock()
	st := p.info
	st.PoolSize = len(p.workers)
	now := time.Now()
	for _, worker := range p.workers {
		if worker.pid != 0 {
			st.Workers++
			if st.PID == 0 {
				st.PID = worker.pid
			}
		}
		for _, started := range worker.starts {
			if now.Sub(started) < restartWindow {
				st.Starts++
			}
		}
	}
	st.Running = st.Workers > 0
	st.Command, st.Dir = append([]string(nil), p.spec.Command...), p.spec.Dir
	st.Stderr = append([]string{}, p.stderr...)
	p.fillProtocolStatus(&st)
	return st
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
