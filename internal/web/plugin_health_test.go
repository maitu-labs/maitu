package web

import (
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
)

func TestPluginHealthDomain(t *testing.T) {
	v2 := plugin.Manifest{Name: "ths-finance", Kind: plugin.KindDataset, Version: "0.1.0", Label: "同花顺金融数据", ProtocolVersion: 2,
		Provides: []plugin.Kind{plugin.KindDataset, plugin.KindStock}, Markets: []string{"CN"}}
	checked := time.Date(2026, 12, 17, 6, 40, 0, 0, time.UTC)
	cases := []struct {
		name   string
		st     ext.Status
		status string
		detail string
	}{
		{"never started", ext.Status{}, job.HealthIdle, "还没有运行"},
		{"negotiated v1", ext.Status{Protocol: 1}, job.HealthIdle, "协议 v1"},
		{"cooldown", ext.Status{Protocol: 2, CooldownUntil: "2026-12-17T07:00:00Z", CooldownReason: "上游限流"}, job.HealthPartial, "冷却中：上游限流，15:00 后再试"},
		{"ok", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthOK, Message: "正常"}, CheckedAt: checked}}, job.HealthOK, "正常"},
		{"degraded + unauthorized", ext.Status{Protocol: 2, Unauthorized: []string{"涨停池"}, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDegraded, Unauthorized: []string{"竞价快照"}}, CheckedAt: checked}}, job.HealthPartial, "未获授权：涨停池、竞价快照"},
		{"down", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDown}, CheckedAt: checked}}, job.HealthMissing, "上游全部不可用"},
		{"down with upstream 504", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDown, Message: "数据由同花顺金融数据 API 提供",
			Upstreams: []ext.HealthUpstream{{Host: "fuyao.aicubes.cn", Requests: 2, Failures: 2, LastStatus: 504, LastAt: &checked}}}, CheckedAt: checked}},
			job.HealthMissing, "上游全部不可用：fuyao.aicubes.cn 最近一次 HTTP 504（14:40）；数据由同花顺金融数据 API 提供"},
		{"down, cannot connect", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDown,
			Upstreams: []ext.HealthUpstream{{Host: "a.example", LastStatus: 0, LastAt: &checked}, {Host: "b.example", LastStatus: 200, LastAt: &checked}}}, CheckedAt: checked}},
			job.HealthMissing, "上游全部不可用：a.example 最近一次连不上（14:40）"},
		{"check failed", ext.Status{Protocol: 2, Health: &ext.HealthState{Error: "插件没有实现 health.check", CheckedAt: checked}}, job.HealthPartial, "健康检查失败"},
	}
	for _, c := range cases {
		d, ok := pluginHealthDomain(v2, c.st, false)
		if !ok || d.Status != c.status || !strings.Contains(d.Detail, c.detail) {
			t.Errorf("%s: got %v %q %q", c.name, ok, d.Status, d.Detail)
		}
		if d.Group != job.HealthGroupOther || d.Domain != "plugin:dataset_source/ths-finance" || len(d.Affects) != 2 {
			t.Errorf("%s: domain %+v", c.name, d)
		}
	}
	if d, _ := pluginHealthDomain(v2, ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthOK}, CheckedAt: checked}}, false); d.Latest != "2026-12-17 14:40" {
		t.Errorf("latest should be Beijing time: %q", d.Latest)
	}
	if _, ok := pluginHealthDomain(v2, ext.Status{Disabled: true}, false); ok {
		t.Error("disabled plugin shown")
	}
	v1 := plugin.Manifest{Name: "csv_source", Kind: plugin.KindMetric, Version: "0.1.0"}
	if _, ok := pluginHealthDomain(v1, ext.Status{Protocol: 1}, false); ok {
		t.Error("v1 plugin shown")
	}
	// T2b：没配置（必填项空着，或插件报了未配置）一律不显示；配好之后未授权、限流、出错照常显示（上面的用例）。
	for name, c := range map[string]struct {
		st      ext.Status
		missing bool
	}{
		"missing required, never started": {ext.Status{}, true},
		"missing required, running":       {ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthOK}, CheckedAt: checked}}, true},
		"reported not configured":         {ext.Status{Protocol: 2, NotConfigured: "未填写 API Key"}, false},
		"health not configured":           {ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthNotConfigured}, CheckedAt: checked}}, false},
	} {
		if d, ok := pluginHealthDomain(v2, c.st, c.missing); ok {
			t.Errorf("%s: 没配置的插件不应出现在数据健康页：%+v", name, d)
		}
	}
	if job.HealthSeverity(job.HealthDisabled) != 0 {
		t.Error("not_configured must not count as a problem")
	}
}
