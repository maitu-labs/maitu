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
