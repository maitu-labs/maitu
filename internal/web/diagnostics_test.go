package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"market-thermometer/internal/job"
)

func TestDiagnosticsAllowlist(t *testing.T) {
	// 普通文本和网址里都放入隐私字段。仅靠去掉 URL 的查询串和口令无法通过。
	private := []string{"fake-password", "fake-model-key", "fake-proxy-user", "fake-proxy-pass", "private.invalid", "600519", "持仓贵州茅台123股"}
	raw := fmt.Sprintf("失败 timeout 口令=%s key=%s https://%s:%s@%s/path 自选%s %s", private[0], private[1], private[2], private[3], private[4], private[5], private[6])
	domains := []job.HealthDomain{
		{Domain: job.HealthDomainStocks, Status: job.HealthMissing, Label: raw, Detail: raw, Source: raw, Recover: raw, Latest: raw, LastError: &job.HealthError{Plain: raw, Raw: raw}},
		{Domain: "plugin:" + raw, Status: job.HealthPartial},
		{Domain: "core.breadth", Status: job.HealthStale, Syncing: true},
		{Domain: job.HealthDomainNews, Status: job.HealthOK},
	}
	logs := &DiagnosticLog{}
	fmt.Fprintln(logs, "错误 connection refused")
	for range 21 {
		fmt.Fprintln(logs, raw)
	}
	fmt.Fprintln(logs, "启动完成")
	got := diagnosticText(versionView{Version: raw, Commit: raw, BuildDate: raw, Engine: raw}, [3]string{raw}, domains, logs)
	for _, secret := range append(private, "市场广度", "资讯", "网络连接失败", "启动完成") {
		if strings.Contains(got, secret) {
			t.Fatalf("诊断文本包含不允许的字段 %q", secret)
		}
	}
	if strings.Count(got, "长时间无响应") != 20 || !strings.Contains(got, "全市场日线（缺失）、插件（不完整）") {
		t.Fatalf("缺少错误类别或异常项: %s", got)
	}
}

// v1.0.2 验收：18 条里多数是同一句“拒绝访问或限流”，看不出是哪个来源。日志取自主实例当天和代码里的写法。
func TestDiagnosticsNamesSourceCategory(t *testing.T) {
	for line, want := range map[string]string{
		"2026/12/26 00:29:19 新闻源 ths_724 失败，5s 后重试：news source ths_724: HTTP 403":                               "资讯源：拒绝访问或限流",
		"新闻源 eastmoney_724 失败，5s 后重试：Get \"https://np-listapi.eastmoney.com/x?k=1\": context deadline exceeded": "资讯源：长时间无响应",
		"中证官网第 1 次请求失败，稍后重试：http 403":                                                                           "指数官网：拒绝访问或限流",
		"✗ 沪深300 市盈率：csindex: http 403":                                                                         "指数官网：拒绝访问或限流",
		"✗ 600519：tdx: dial tcp 192.0.2.1:7709: connection refused":                                             "行情源：网络连接失败",
		"首页全市场扫描失败：tdx 行情读取：i/o timeout":                                                                        "行情源：长时间无响应",
		"✗ 永续 okx BTCUSDT 资金费率：HTTP 429":                                                                        "加密行情源：拒绝访问或限流",
		"推送失败，渠道 ID 1，第 2 次，1m0s 后重试：timeout":                                                                   "消息推送：长时间无响应",
		"ai call failed purpose=\"x\" status=429":                                                               "AI 模型：拒绝访问或限流",
		"web: request 1 failed: context deadline exceeded":                                                      "页面请求：长时间无响应",
		"信号表现：评估失败：boom":                                                                                        "其他：其他错误",
	} {
		logs := &DiagnosticLog{}
		fmt.Fprintln(logs, line)
		if got := logs.summary(); !strings.Contains(got, " "+want) {
			t.Errorf("%s\n得到 %q，应含 %q", line, got, want)
		}
	}
}

func TestDiagnosticsEndpoint(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	t.Cleanup(srv.Close)
	if w := do(h, http.MethodGet, "/api/diagnostics", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", w.Code)
	}
	w := do(h, http.MethodGet, "/api/diagnostics", "", testAdminCookies(t, h), "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d headers %v", w.Code, w.Header())
	}
	for _, want := range []string{"版本 dev", "主库", "行情库", "盘口库", "字节", "数据异常", "最近错误"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestHealthInitAndHistoryAreNotAnomalies(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	t.Cleanup(srv.Close)
	ctx := t.Context()
	srv.opt.Init = job.NewInitializer(srv.runner)
	srv.opt.Init.Start(ctx, "test")
	for _, paused := range []bool{false, true} {
		if paused {
			srv.opt.Init.Pause(ctx)
		}
		domains := []job.HealthDomain{
			{Domain: job.HealthDomainStocks, Status: job.HealthMissing},
			{Domain: job.HealthDomainNews, Status: job.HealthMissing},
		}
		var res dataHealthResponse
		srv.markSyncing(srv.healthProgress(ctx), &res, domains)
		_, n := job.HealthRollup(domains)
		if res.InitPaused != paused || res.Initializing == paused || n != 1 || !domains[0].Syncing || domains[1].Syncing {
			t.Fatalf("paused %v: %+v %+v", paused, res, domains)
		}
	}
	if got := strings.Join(syncingDomains("derived"), ","); got != "core.breadth,core.temperature" {
		t.Fatalf("历史重算应只覆盖广度和温度: %s", got)
	}
}
