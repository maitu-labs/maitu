package pmarket

import (
	"os"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
)

// Z1：插件装好但还没填 Key 时，插件中心要写“填写设置后启用”，不能显示“运行中 / 已就绪”。
func TestSetupHint(t *testing.T) {
	fields := []plugin.Field{{Key: "api_key", Label: "API Key", Secret: true, Required: true}, {Key: "rate", Label: "每秒请求上限"}}
	okHealth := &ext.HealthState{HealthReport: ext.HealthReport{Status: "ok"}}
	ncHealth := &ext.HealthState{HealthReport: ext.HealthReport{Status: "not_configured", Message: "填写同花顺 API Key 后启用"}}
	cases := []struct {
		name       string
		cfg        map[string]string
		st         ext.Status
		remembered string
		want       string
	}{
		{"插件报告的未配置说明优先", map[string]string{"api_key": "k"}, ext.Status{NotConfigured: "填写 Key 后启用", Health: okHealth}, "", "填写 Key 后启用"},
		{"健康检查自报 not_configured", map[string]string{"api_key": "k"}, ext.Status{Health: ncHealth}, "", "填写同花顺 API Key 后启用"},
		{"必填项为空", map[string]string{}, ext.Status{}, "", "点“配置”填写「API Key」后启用"},
		{"进程还没跑过时用安装时记住的说明", map[string]string{"api_key": "k"}, ext.Status{}, "安装时：未配置", "安装时：未配置"},
		{"已经正常跑过就不再用安装时的说明", map[string]string{"api_key": "k"}, ext.Status{Health: okHealth}, "安装时：未配置", ""},
		{"都配好了", map[string]string{"api_key": "k"}, ext.Status{Health: okHealth}, "", ""},
	}
	for _, c := range cases {
		if got := setupHint(plugin.KindDataset, fields, c.cfg, c.st, c.remembered); got != c.want {
			t.Fatalf("%s：得到 %q，想要 %q", c.name, got, c.want)
		}
	}
	// 推送渠道的必填项填在每个机器人上，插件记录里永远是空的，不能因此显示“待填写设置”。
	if got := setupHint(plugin.KindNotifier, fields, map[string]string{}, ext.Status{}, ""); got != "" {
		t.Fatalf("notifier 不该提示待填写设置：%q", got)
	}
}

func TestNotConfiguredHintMasksSecrets(t *testing.T) {
	fields := []plugin.Field{{Key: "api_key", Label: "API Key", Secret: true}, {Key: "mode", Label: "模式"}}
	cfg := map[string]string{"api_key": "sk-secret-123", "mode": "fast"}
	got := notConfiguredHint(healthResult{Status: "not_configured", Message: "Key sk-secret-123 无效，模式 fast"}, fields, cfg)
	if strings.Contains(got, "sk-secret-123") || !strings.Contains(got, plugin.MaskPrefix) || !strings.Contains(got, "fast") {
		t.Fatalf("密钥没有抹掉或误抹了普通配置：%q", got)
	}
	if got := notConfiguredHint(healthResult{Status: "not_configured"}, fields, cfg); got != defaultSetupHint {
		t.Fatalf("没有说明时应给默认提示：%q", got)
	}
	if got := notConfiguredHint(healthResult{Status: "ok"}, fields, cfg); got != "" {
		t.Fatalf("已配置不该有提示：%q", got)
	}
}

// 安装时的健康检查报告未配置（自报 not_configured 或返回 -32001）都要记成“需要先填设置”，且仍算通过。
func TestProbeHealthReportNotConfigured(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/plugin.json", []byte(`{"name":"probe_z1","kind":"strategy","version":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := ext.Spec{Dir: dir, Command: []string{os.Args[0], "-test.run=^TestHelperP3Plugin$"}, Timeout: 10 * time.Second, Env: []string{"GO_P3_HELPER=1"}}
	for mode, want := range map[string]string{"not_configured": "自检：not_configured", "notconfigured": defaultSetupHint, "ok": ""} {
		res, err := probeHealthReport(t.Context(), spec, map[string]string{"health": mode})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if got := notConfiguredHint(res, nil, nil); got != want {
			t.Fatalf("mode %s：得到 %q，想要 %q", mode, got, want)
		}
	}
}

// Z2：插件按需懒启动，重启或改配置之后还没跑过、也没通过安装时的健康检查，卡片写“未检查”，不能是绿色“已就绪”。
func TestProcessState(t *testing.T) {
	okHealth := &ext.HealthState{HealthReport: ext.HealthReport{Status: "ok"}}
	cases := []struct {
		name    string
		st      ext.Status
		checked bool
		want    string
	}{
		{"重启后还没跑过", ext.Status{}, false, "未检查"},
		{"安装时健康检查通过、还没跑过", ext.Status{}, true, "已就绪"},
		{"跑过一次（握手完成）后进程已退出", ext.Status{Protocol: 1}, false, "已就绪"},
		{"有过 health.check", ext.Status{Health: okHealth}, false, "已就绪"},
		{"正在运行", ext.Status{Running: true}, false, "运行中"},
		{"运行出错", ext.Status{LastError: "boom"}, false, "运行异常"},
		{"进程在跑但最近出错还没恢复", ext.Status{Running: true, LastError: "boom"}, false, "运行异常"},
		{"已停用优先", ext.Status{Disabled: true, Running: true}, true, "已停用"},
	}
	for _, c := range cases {
		if got := ProcessState(c.st, c.checked); got != c.want {
			t.Fatalf("%s：得到 %q，想要 %q", c.name, got, c.want)
		}
	}
}
