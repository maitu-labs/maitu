package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"market-thermometer/internal/plugin"
)

// 协议 v2 的宿主侧逻辑：initialize 版本协商，以及标准错误码引起的“未配置 / 未授权 / 限流冷却 / 上游退避”。
// 这些处理只对协商为 v2 的插件生效，v1 插件的行为与之前逐位一致。

// negotiated 是 initialize 握手的结果。
type negotiated struct {
	done     bool
	protocol int
	caps     []string
	markets  []string
}

// initResult 是 v2 插件 initialize 的回包。
type initResult struct {
	ProtocolVersion int      `json:"protocolVersion,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	Markets         []string `json:"markets,omitempty"`
}

const (
	maxCapabilities = 200
	maxCapLen       = 64
)

// initialize 发送握手：清单没写 protocolVersion: 2 的插件收到的内容与 v1 完全一样（{protocol: 1, config}），回包不解析。
func (p *processWorker) initialize(ctx context.Context) error {
	m := p.manifest
	if m.Protocol() < plugin.ProtocolV2 {
		init := map[string]any{"protocol": ProtocolVersion, "config": orEmpty(p.config)}
		if err := p.roundTrip(ctx, "initialize", init, nil); err != nil {
			return err
		}
		p.setNegotiated(negotiated{done: true, protocol: plugin.ProtocolV1, caps: m.Capabilities, markets: m.Markets})
		return nil
	}
	init := map[string]any{"protocol": plugin.ProtocolV2, "hostVersion": plugin.HostVersion(), "config": orEmpty(p.config)}
	var raw json.RawMessage
	if err := p.roundTrip(ctx, "initialize", init, &raw); err != nil {
		return err
	}
	n, warn, err := negotiate(m, raw)
	if err != nil {
		return err
	}
	if warn != "" {
		p.logStderr("[宿主] " + warn)
	}
	p.setNegotiated(n)
	return nil
}

// negotiate 解析 v2 插件的 initialize 回包。回 {}、null 或 protocolVersion 1 的按 v1 处理。
func negotiate(m plugin.Manifest, raw json.RawMessage) (negotiated, string, error) {
	v1 := negotiated{done: true, protocol: plugin.ProtocolV1, caps: m.Capabilities, markets: m.Markets}
	var res initResult
	if len(raw) == 0 || string(raw) == "null" {
		return v1, "清单声明协议 v2，但 initialize 没有回报 protocolVersion，按 v1 处理", nil
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return v1, "清单声明协议 v2，但 initialize 回包格式不对，按 v1 处理：" + truncate(err.Error(), 200), nil
	}
	switch res.ProtocolVersion {
	case 0, plugin.ProtocolV1:
		return v1, "清单声明协议 v2，但 initialize 回报的是 v1，按 v1 处理", nil
	case plugin.ProtocolV2:
	default:
		return negotiated{}, "", fmt.Errorf("插件回报协议 v%d，主程序发出的是 v%d", res.ProtocolVersion, plugin.ProtocolV2)
	}
	n := negotiated{done: true, protocol: plugin.ProtocolV2, caps: m.Capabilities, markets: m.Markets}
	if res.Capabilities != nil {
		n.caps = cleanCapabilities(res.Capabilities)
	}
	var warn string
	if res.Markets != nil {
		n.markets = nil
		var dropped []string
		for _, mk := range res.Markets {
			switch {
			case m.HasMarket(mk) && !slices.Contains(n.markets, mk):
				n.markets = append(n.markets, mk)
			case !m.HasMarket(mk):
				dropped = append(dropped, truncate(mk, 10))
			}
		}
		if len(dropped) > 0 {
			warn = "initialize 回报了清单 markets 之外的市场，已忽略：" + strings.Join(dropped, "、")
		}
	}
	return n, warn, nil
}

func cleanCapabilities(in []string) []string {
	out := []string{}
	for _, c := range in {
		c = strings.TrimSpace(c)
		if c == "" || len(c) > maxCapLen || slices.Contains(out, c) {
			continue
		}
		out = append(out, c)
		if len(out) >= maxCapabilities {
			break
		}
	}
	return out
}

func (p *Process) setNegotiated(n negotiated) {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	p.nego = n
}

// ensureNegotiated 确保插件至少完成过一次握手，以便按协商后的能力与市场判断要不要调用。
// 已经握手过时什么都不做；否则像普通调用一样借一个进程并启动它。
func (p *Process) ensureNegotiated(ctx context.Context) error {
	p.guardMu.Lock()
	done := p.nego.done
	p.guardMu.Unlock()
	if done {
		return nil
	}
	if p.mux != nil {
		p.mu.RLock()
		defer p.mu.RUnlock()
		if p.disabled {
			return ErrDisabled
		}
		_, err := p.mux.ensure(ctx)
		return err
	}
	worker, err := p.borrow(ctx)
	if err != nil {
		return err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	defer p.release(worker)
	if p.disabled {
		return ErrDisabled
	}
	if worker.cmd != nil {
		return nil
	}
	worker.launched = time.Time{}
	defer func() { worker.launched = time.Time{} }()
	return worker.start(ctx)
}

// Protocol 返回协商后的协议版本；插件还没启动过时返回清单声明的版本。
func (p *Process) Protocol() int {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	if p.nego.done {
		return p.nego.protocol
	}
	return p.manifest.Protocol()
}

func (p *Process) isV2() bool {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	return p.nego.done && p.nego.protocol >= plugin.ProtocolV2
}

// Capabilities 返回协商后的能力（没启动过时用清单声明的）。
func (p *Process) Capabilities() []string {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	if p.nego.done {
		return slices.Clone(p.nego.caps)
	}
	return slices.Clone(p.manifest.Capabilities)
}

// HasCapability 判断插件是否声明了某项能力。
func (p *Process) HasCapability(c string) bool { return slices.Contains(p.Capabilities(), c) }

// Markets 返回协商后的市场（没启动过时用清单声明的）。
func (p *Process) Markets() []string {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	if p.nego.done {
		return slices.Clone(p.nego.markets)
	}
	return slices.Clone(p.manifest.Markets)
}

// ---- 标准错误码处理 ----

const (
	unauthorizedRetry = 24 * time.Hour   // -32002：24 小时后再试
	downStreakLimit   = 5                // -32003：连续失败 5 次后冷却
	downCooldown      = 10 * time.Minute // -32003 冷却时长
	defaultRetryAfter = time.Minute      // -32029 没给 retryAfterSec 时的冷却
	maxRetryAfter     = time.Hour        // -32029 冷却上限
)

// v8-G0：按方法单独冷却的新方法，-32003 连续失败后的冷却时长（-32029 仍按 retryAfterSec）。
const isolatedDownCooldown = time.Minute

var (
	// clock 与 upstreamBackoff 可在测试中替换，避免真的等待 1、3、10 秒。
	clock           = time.Now
	upstreamBackoff = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}
)

type unauthorizedEntry struct {
	label string
	until time.Time
}

type guardState struct {
	notConfigured  string                       // -32001 的说明；非空时除 health.check 外的调用直接返回
	unauthorized   map[string]unauthorizedEntry // -32002：按调用范围（方法或数据集）记录
	missing        map[string]bool              // -32601：缺失的方法
	cooldownUntil  time.Time                    // -32029 / -32003 冷却到期
	cooldownCode   int
	cooldownReason string
	downStreak     int // 连续 -32003 次数
	// v8-G0：按方法单独冷却的方法（callIsolated）各自的状态，不进上面的进程级冷却和连续失败计数。
	methodCooldown map[string]methodCooldown
	methodDown     map[string]int
}

type methodCooldown struct {
	until  time.Time
	code   int
	reason string
}

// resetProtocolState 在改配置时调用：清掉冷却状态、协商结果和最近一次健康检查（进程会重启并重新握手，
// 填了 Key 后能力可能变多；旧的“not_configured”健康结果不能让插件页和数据健康页继续当成没配置），
// 并记下要从状态文字里抹掉的密钥值。
func (p *Process) resetProtocolState(cfg map[string]string) {
	secrets := map[string]string{}
	for _, f := range p.manifest.Config {
		if v := cfg[f.Key]; f.Secret && v != "" {
			secrets[f.Key] = v
		}
	}
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	p.guard = guardState{}
	p.nego = negotiated{}
	p.health.last = nil
	p.secrets = secrets
}

// scrub 从插件写的文字（日志、错误、健康说明）里抹掉密钥配置值。调用方持有 guardMu。
func (p *Process) scrub(s string) string {
	if s == "" || len(p.secrets) == 0 {
		return s
	}
	return plugin.Scrub(p.manifest.Config, p.secrets, errors.New(s)).Error()
}

// guardBypass：这些方法不受冷却影响（插件要能随时报告自己的状态）。
func guardBypass(method string) bool { return method == "health.check" || method == "shutdown" }

// callScoped 是带 v2 错误码处理的调用。scope 是“未授权”记录的范围：普通方法就是方法名，dataset.fetch 是数据集 ID。
func (p *Process) callScoped(ctx context.Context, scope, method string, params, result any) error {
	bypass := guardBypass(method)
	for attempt := 0; ; attempt++ {
		if !bypass {
			if err := p.guardCheck(method, scope); err != nil {
				return err
			}
		}
		err := p.callOnce(ctx, method, params, result)
		if bypass {
			return err
		}
		if err == nil {
			p.guardSuccess()
			return nil
		}
		var re *rpcError
		if !errors.As(err, &re) || !p.isV2() {
			return err
		}
		// 下单不自动重试（即使有 client_order_id 幂等，也交给调用方决定）。
		if retry := p.guardRecord(method, scope, re); !retry || attempt >= len(upstreamBackoff) || method == "broker.place" {
			return err
		}
		timer := time.NewTimer(upstreamBackoff[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
}

// guardCheck 在冷却期内直接返回错误（错误码与插件返回的一致，调用方可用 errors.Is 判断并走备用源）。
func (p *Process) guardCheck(method, scope string) error {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	g := &p.guard
	now := clock()
	if g.notConfigured != "" {
		return &rpcError{Code: CodeNotConfigured, Message: g.notConfigured}
	}
	if !g.cooldownUntil.IsZero() {
		if now.Before(g.cooldownUntil) {
			return &rpcError{Code: g.cooldownCode, Message: fmt.Sprintf("插件 %s %s，冷却到 %s 后再试", p.manifest.Name, g.cooldownReason, g.cooldownUntil.Format("15:04:05"))}
		}
		g.cooldownUntil, g.cooldownCode, g.cooldownReason = time.Time{}, 0, ""
	}
	if g.missing[method] {
		return &rpcError{Code: CodeMethodNotFound, Message: "插件不支持方法 " + method}
	}
	if u, ok := g.unauthorized[scope]; ok {
		if now.Before(u.until) {
			return &rpcError{Code: CodeUnauthorized, Message: fmt.Sprintf("插件 %s 未获授权：%s（%s 后再试）", p.manifest.Name, u.label, u.until.Format("01-02 15:04"))}
		}
		delete(g.unauthorized, scope)
	}
	return nil
}

func (p *Process) guardSuccess() {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	p.guard.downStreak = 0
}

// guardRecord 记录插件返回的标准错误码，返回是否应退避重试（只有 -32003 且还没到连续失败上限时）。
func (p *Process) guardRecord(method, scope string, re *rpcError) bool {
	d := re.data()
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	g := &p.guard
	now := clock()
	switch re.Code {
	case CodeMethodNotFound:
		if g.missing == nil {
			g.missing = map[string]bool{}
		}
		g.missing[method] = true
	case CodeNotConfigured:
		g.notConfigured = truncate(orDefault(strings.TrimSpace(re.Message), "插件未配置"), 200)
	case CodeUnauthorized:
		if g.unauthorized == nil {
			g.unauthorized = map[string]unauthorizedEntry{}
		}
		label := scope
		if c := strings.TrimSpace(d.Capability); c != "" {
			label = truncate(c, 100)
		}
		g.unauthorized[scope] = unauthorizedEntry{label: label, until: now.Add(unauthorizedRetry)}
	case CodeRateLimited:
		wait := time.Duration(d.RetryAfterSec) * time.Second
		if wait <= 0 {
			wait = defaultRetryAfter
		}
		wait = min(wait, maxRetryAfter)
		reason := "上游限流"
		if u := strings.TrimSpace(d.Upstream); u != "" {
			reason += "（" + truncate(u, 100) + "）"
		}
		g.setCooldown(now.Add(wait), CodeRateLimited, reason)
	case CodeUpstreamDown:
		g.downStreak++
		if g.downStreak >= downStreakLimit {
			g.downStreak = 0
			g.setCooldown(now.Add(downCooldown), CodeUpstreamDown, fmt.Sprintf("上游连续 %d 次不可用", downStreakLimit))
			return false
		}
		return true
	}
	return false
}

// ---- v8-G0：按方法单独冷却 ----
//
// market_source 的 v8 新方法（财报日、一致预期、资讯、季度财务）上游是 Yahoo、东财，失败不能连累同一进程的报价：
//   - -32003 不退避重试，直接返回给调用方（当作“暂未取到”，下次再取）；同一方法连续 downStreakLimit 次后只冷却这个方法
//     isolatedDownCooldown（短：插件回 -32003 也可能是“后台还在取，几秒后就有”，冷却久了会压住马上就有的结果）；
//   - -32029 按 retryAfterSec 只冷却这个方法；
//   - 成功或失败都不动进程级的连续失败计数，已有方法的冷却与重试行为不变；
//   - -32601 / -32001 / -32002 与普通调用相同（缺失按方法、未配置按插件、未授权按方法）；
//   - 进程级冷却（由已有方法触发）期间照样直接返回。

// callIsolated 是按方法单独冷却、不重试的调用。
func (p *Process) callIsolated(ctx context.Context, method string, params, result any) error {
	if err := p.guardCheck(method, method); err != nil {
		return err
	}
	if err := p.methodGuardCheck(method); err != nil {
		return err
	}
	err := p.callOnce(ctx, method, params, result)
	if err == nil {
		p.guardMu.Lock()
		delete(p.guard.methodDown, method)
		p.guardMu.Unlock()
		return nil
	}
	var re *rpcError
	if !errors.As(err, &re) || !p.isV2() {
		return err
	}
	switch re.Code {
	case CodeUpstreamDown, CodeRateLimited:
		p.methodGuardRecord(method, re)
	default:
		p.guardRecord(method, method, re) // 其余错误码不涉及进程级冷却
	}
	return err
}

func (p *Process) methodGuardCheck(method string) error {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	c, ok := p.guard.methodCooldown[method]
	if !ok {
		return nil
	}
	if clock().Before(c.until) {
		return &rpcError{Code: c.code, Message: fmt.Sprintf("插件 %s 的 %s %s，冷却到 %s 后再试", p.manifest.Name, method, c.reason, c.until.Format("15:04:05"))}
	}
	delete(p.guard.methodCooldown, method)
	return nil
}

func (p *Process) methodGuardRecord(method string, re *rpcError) {
	d := re.data()
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	g := &p.guard
	if g.methodCooldown == nil {
		g.methodCooldown = map[string]methodCooldown{}
	}
	if g.methodDown == nil {
		g.methodDown = map[string]int{}
	}
	now := clock()
	switch re.Code {
	case CodeRateLimited:
		wait := time.Duration(d.RetryAfterSec) * time.Second
		if wait <= 0 {
			wait = defaultRetryAfter
		}
		wait = min(wait, maxRetryAfter)
		reason := "上游限流"
		if u := strings.TrimSpace(d.Upstream); u != "" {
			reason += "（" + truncate(u, 100) + "）"
		}
		g.methodCooldown[method] = methodCooldown{until: now.Add(wait), code: CodeRateLimited, reason: reason}
	case CodeUpstreamDown:
		g.methodDown[method]++
		if g.methodDown[method] >= downStreakLimit {
			delete(g.methodDown, method)
			g.methodCooldown[method] = methodCooldown{until: now.Add(isolatedDownCooldown), code: CodeUpstreamDown, reason: fmt.Sprintf("上游连续 %d 次不可用", downStreakLimit)}
		}
	}
}

func (g *guardState) setCooldown(until time.Time, code int, reason string) {
	if until.After(g.cooldownUntil) {
		g.cooldownUntil, g.cooldownCode, g.cooldownReason = until, code, reason
	}
}

// fillProtocolStatus 把协商结果与冷却状态写进管理页状态。调用方持有 infoMu；这里只取 guardMu，不反向加锁。
func (p *Process) fillProtocolStatus(st *Status) {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	if p.nego.done {
		st.Protocol = p.nego.protocol
		st.Capabilities = slices.Clone(p.nego.caps)
		st.Markets = slices.Clone(p.nego.markets)
	}
	g := p.guard
	now := clock()
	st.NotConfigured = p.scrub(g.notConfigured)
	for _, u := range g.unauthorized {
		if label := p.scrub(u.label); now.Before(u.until) && !slices.Contains(st.Unauthorized, label) {
			st.Unauthorized = append(st.Unauthorized, label)
		}
	}
	sort.Strings(st.Unauthorized)
	if now.Before(g.cooldownUntil) {
		st.CooldownUntil = g.cooldownUntil.UTC().Format(time.RFC3339)
		st.CooldownReason = p.scrub(g.cooldownReason)
	}
	if p.health.last != nil {
		h := *p.health.last
		h.Message, h.Error = p.scrub(h.Message), p.scrub(h.Error)
		h.Unauthorized = make([]string, 0, len(p.health.last.Unauthorized))
		for _, u := range p.health.last.Unauthorized {
			h.Unauthorized = append(h.Unauthorized, p.scrub(u))
		}
		h.Upstreams = slices.Clone(h.Upstreams)
		st.Health = &h
	}
	// 插件自己写的日志与错误同样抹掉密钥（插件把 Key 打进 stderr 时不会出现在插件页）。
	st.LastError = p.scrub(st.LastError)
	for i, line := range st.Stderr {
		st.Stderr[i] = p.scrub(line)
	}
}
