package web

import (
	"testing"
	"time"

	"market-thermometer/internal/job"
)

// v7 W1：数据健康页每一条不正常的行都要有出口——能修的有一键修复，不能手动修的写清楚什么时候自动恢复。
// 空库新实例几乎每个数据域都不正常，正好把所有分支走一遍。
func TestDataHealthEveryProblemHasAnExit(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	now := time.Date(2026, 12, 21, 17, 17, 0, 0, time.FixedZone("CST", 8*3600))
	srv.now = func() time.Time { return now }
	res := srv.buildDataHealth(t.Context(), now, srv.healthProgress(t.Context()))
	problems := 0
	for _, d := range res.Domains {
		if job.HealthSeverity(d.Status) == 0 {
			continue
		}
		problems++
		if (d.Fix == nil || d.Syncing) && d.Recover == "" {
			t.Errorf("%s（%s，%s）：操作列是空的——没有一键修复，也没写什么时候自动恢复", d.Domain, d.Label, d.Status)
		}
	}
	if problems == 0 {
		t.Fatal("空库应当有不正常的数据域")
	}
}

func TestEnsureHealthExits(t *testing.T) {
	ds := []job.HealthDomain{
		{Domain: job.HealthDomainQuotes, Status: job.HealthPartial},
		{Domain: "plugin:ths", Status: job.HealthPartial},
		{Domain: "stocks.daily", Status: job.HealthStale, Fix: &job.HealthFix{Action: "sync.stocks", Label: "同步"}},
		{Domain: "stocks.daily2", Status: job.HealthStale, Syncing: true},
		{Domain: "x", Status: job.HealthSuspect},
		{Domain: job.HealthDomainAmountPair, Status: job.HealthSuspect, Recover: "自己写的"},
		{Domain: "y", Status: job.HealthOK},
	}
	ensureHealthExits(ds)
	want := []string{healthRecover[job.HealthDomainQuotes], "到“插件”页查看、启用或升级这个插件", "", "后台补齐完成后自动恢复，进度见下方任务", healthRecoverFallback, "自己写的", ""}
	for i, d := range ds {
		if d.Recover != want[i] {
			t.Errorf("%s：%q，应为 %q", d.Domain, d.Recover, want[i])
		}
	}
}
