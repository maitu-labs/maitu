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
		{"not configured", ext.Status{Protocol: 2, NotConfigured: "未填写 API Key"}, job.HealthDisabled, "填写 Key 后启用"},
		{"not configured via health", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthNotConfigured}, CheckedAt: checked}}, job.HealthDisabled, "填写 Key 后启用"},
		{"negotiated v1", ext.Status{Protocol: 1}, job.HealthIdle, "协议 v1"},
		{"cooldown", ext.Status{Protocol: 2, CooldownUntil: "2026-12-17T07:00:00Z", CooldownReason: "上游限流"}, job.HealthPartial, "冷却中：上游限流，15:00 后再试"},
		{"ok", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthOK, Message: "正常"}, CheckedAt: checked}}, job.HealthOK, "正常"},
		{"degraded + unauthorized", ext.Status{Protocol: 2, Unauthorized: []string{"涨停池"}, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDegraded, Unauthorized: []string{"竞价快照"}}, CheckedAt: checked}}, job.HealthPartial, "未获授权：涨停池、竞价快照"},
		{"down", ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthDown}, CheckedAt: checked}}, job.HealthMissing, "上游全部不可用"},
		{"check failed", ext.Status{Protocol: 2, Health: &ext.HealthState{Error: "插件没有实现 health.check", CheckedAt: checked}}, job.HealthPartial, "健康检查失败"},
	}
	for _, c := range cases {
		d, ok := pluginHealthDomain(v2, c.st)
		if !ok || d.Status != c.status || !strings.Contains(d.Detail, c.detail) {
			t.Errorf("%s: got %v %q %q", c.name, ok, d.Status, d.Detail)
		}
		if d.Group != job.HealthGroupOther || d.Domain != "plugin:dataset_source/ths-finance" || len(d.Affects) != 2 {
			t.Errorf("%s: domain %+v", c.name, d)
		}
	}
	if d, _ := pluginHealthDomain(v2, ext.Status{Protocol: 2, Health: &ext.HealthState{HealthReport: ext.HealthReport{Status: ext.HealthOK}, CheckedAt: checked}}); d.Latest != "2026-12-17 14:40" {
		t.Errorf("latest should be Beijing time: %q", d.Latest)
	}
	if _, ok := pluginHealthDomain(v2, ext.Status{Disabled: true}); ok {
		t.Error("disabled plugin shown")
	}
	v1 := plugin.Manifest{Name: "csv_source", Kind: plugin.KindMetric, Version: "0.1.0"}
	if _, ok := pluginHealthDomain(v1, ext.Status{Protocol: 1}); ok {
		t.Error("v1 plugin shown")
	}
	if job.HealthSeverity(job.HealthDisabled) != 0 {
		t.Error("not_configured must not count as a problem")
	}
}
