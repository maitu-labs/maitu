package web

import (
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v7 W1：主实例 12-21 的例行同步——17:30:40 极速同步部分失败，17:32:20 全市场日线因通达信证券清单 EOF 失败，
// 18:02:30 自动重试。数据健康“今日例行同步”要说清哪一步没成功、什么时候自动重试，并给“立即重试同步”。
func TestDailySyncDomain(t *testing.T) {
	domain := func(jobs []store.JobRun, now time.Time, trading, off bool) job.HealthDomain {
		return dailySyncDomain(jobs, now, trading, off, job.DefaultScheduleStart, job.DefaultScheduleDeadline)
	}
	bj := func(hh, mm int) time.Time { return time.Date(2026, 12, 21, hh, mm, 0, 0, ds.Shanghai) }
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	fast := store.JobRun{ID: 132, Job: "sync-fast", Status: "partial", StartedAt: utc(bj(17, 30)), FinishedAt: utc(bj(17, 30)),
		Detail: "部分失败：中国10年期国债收益率, 两融融资买入额, A股总流通市值；部分重点标的未更新"}
	full := store.JobRun{ID: 133, Job: "breadth", Status: "failed", StartedAt: utc(bj(17, 32)), FinishedAt: utc(bj(17, 32)),
		Detail: "证券清单不可用，已保留本地日线和市场广度：tdx: tdx 证券清单（市场 0）：EOF\nstockdb: Get \"http://10.0.0.8:7899/?json=1\": dial tcp 10.0.0.8:7899: connect: connection refused"}
	old := store.JobRun{ID: 131, Job: "sync-fast", Status: "done", StartedAt: "2026-12-18T09:30:00Z", FinishedAt: "2026-12-18T09:31:00Z"}

	if d := domain([]store.JobRun{old}, bj(17, 10), true, false); d.Status != job.HealthIdle {
		t.Fatalf("17:30 之前：%+v", d)
	}
	if d := domain(nil, bj(17, 40), false, false); d.Status != job.HealthIdle || !strings.Contains(d.Detail, "休市") {
		t.Fatalf("休市日：%+v", d)
	}
	if d := domain([]store.JobRun{old}, bj(17, 40), true, false); d.Status != job.HealthIdle || strings.Contains(d.Detail, "schedule") {
		t.Fatalf("调度开着时不写 -schedule=false：%+v", d)
	}
	if d := domain([]store.JobRun{old}, bj(17, 40), true, true); !strings.Contains(d.Detail, "-schedule=false") {
		t.Fatalf("调度关着时写明：%+v", d)
	}
	if d := domain([]store.JobRun{full, fast}, bj(17, 40), true, true); d.Fix == nil || d.Recover != "" {
		t.Fatalf("调度关着时没有自动重试，只留按钮：%+v", d)
	}

	d := domain([]store.JobRun{full, fast, old}, bj(17, 40), true, false)
	if d.Status != job.HealthPartial || d.Fix == nil || d.Fix.Action != "sync.core" {
		t.Fatalf("两步都没成功：%+v", d)
	}
	for _, want := range []string{"极速同步（17:30）部分失败：中国10年期国债收益率", "全市场日线（17:32）证券清单不可用，已保留本地日线和市场广度"} {
		if !strings.Contains(d.Detail, want) {
			t.Fatalf("说明里要有 %q：%s", want, d.Detail)
		}
	}
	if !strings.Contains(d.Recover, "每 30 分钟自动重试，最多 3 次") || !strings.Contains(d.Recover, "全市场日线 30 分钟后自动重试") {
		t.Fatalf("写清什么时候自动重试：%q", d.Recover)
	}
	if strings.Contains(d.Detail, "10.0.0.8") || d.LastError == nil || strings.Contains(d.LastError.Raw, "10.0.0.8") || !strings.Contains(d.LastError.Raw, "EOF") {
		t.Fatalf("原文进悬停、不带地址：%+v", d.LastError)
	}

	// 只有全市场日线失败：按钮是重试全市场同步。
	fastOK := fast
	fastOK.Status, fastOK.Detail = "done", "完成"
	if d := domain([]store.JobRun{full, fastOK}, bj(17, 40), true, false); d.Fix == nil || d.Fix.Action != "sync.stocks" {
		t.Fatalf("只有全市场失败：%+v", d.Fix)
	}
	// 18:02 自动重试在跑：正常，写“同步中”。
	retry := store.JobRun{ID: 134, Job: "breadth", Status: "running", StartedAt: utc(bj(18, 2))}
	if d := domain([]store.JobRun{retry, full, fastOK}, bj(18, 15), true, false); d.Status != job.HealthOK || !strings.Contains(d.Detail, "全市场日线同步中（18:02 开始）") {
		t.Fatalf("重试进行中：%+v", d)
	}
	// 12-21 18:24 主实例：极速同步重跑仍部分失败（两融、流通市值超时），18:25 只同步核心指标成功——核心这一步算齐了。
	fast2 := store.JobRun{ID: 135, Job: "sync-fast", Status: "partial", StartedAt: utc(bj(18, 24)), FinishedAt: utc(bj(18, 24)), Detail: "部分失败：两融融资买入额, A股总流通市值"}
	core := store.JobRun{ID: 136, Job: "sync-core", Status: "done", StartedAt: utc(bj(18, 25)), FinishedAt: utc(bj(18, 26)), Detail: "7 个指标同步完成"}
	full2 := store.JobRun{ID: 134, Job: "breadth", Status: "done", StartedAt: utc(bj(18, 2)), FinishedAt: utc(bj(18, 22))}
	if d := domain([]store.JobRun{core, fast2, full2, full, fast}, bj(18, 30), true, false); d.Status != job.HealthOK || !strings.Contains(d.Detail, "核心指标同步 18:26，全市场日线 18:22") {
		t.Fatalf("重试成功后正常：%+v", d)
	}
	// 都成功了。
	retry.Status, retry.FinishedAt = "done", utc(bj(18, 55))
	if d := domain([]store.JobRun{retry, full, fastOK}, bj(19, 0), true, false); d.Status != job.HealthOK || !strings.Contains(d.Detail, "全市场日线 18:55") {
		t.Fatalf("完成：%+v", d)
	}
}

func TestJobPlain(t *testing.T) {
	if got := jobPlain("证券清单不可用，已保留本地日线：tdx: EOF", "x"); got != "证券清单不可用，已保留本地日线" {
		t.Fatal(got)
	}
	if got := jobPlain("部分失败：中国10年期国债收益率, 两融融资买入额", "x"); got != "部分失败：中国10年期国债收益率, 两融融资买入额" {
		t.Fatal(got)
	}
	if got := jobPlain("", "没有全部成功"); got != "没有全部成功" {
		t.Fatal(got)
	}
}

// 主实例 12-22：全市场日线 18:20 已补齐，18:21 数据健康仍写“日线应至 12-21”。同步完成后按当天算，完成前仍按上一交易日。
func TestStockDateAdvancesWhenDailySyncDone(t *testing.T) {
	at := func(hh, mm int) time.Time { return time.Date(2026, 12, 22, hh, mm, 0, 0, ds.Shanghai) }
	h, st, _ := newHealthServer(t, at(18, 21))
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600001", Kind: ds.KindStock}}, at(18, 2)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{
		"600000": {{Date: "2026-12-21", Close: 1, Mult: 1}, {Date: "2026-12-22", Close: 1, Mult: 1}},
		"600001": {{Date: "2026-12-21", Close: 1, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	id, err := st.JobStart(ctx, fullStocksJob, at(18, 2))
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: st}
	if got := (job.HealthCalendar{}).HealthStockDate(at(18, 10), srv.lastFullStocks(ctx)); got != "2026-12-21" {
		t.Fatalf("同步还在跑时按上一交易日，得到 %s", got)
	}
	if err := st.JobFinish(ctx, id, "done", "完成", at(18, 20)); err != nil {
		t.Fatal(err)
	}
	res := getHealth(t, h, cookies)
	d := healthDomain(t, res, job.HealthDomainStocks)
	if res.Expected != "2026-12-22" || d.Expected != "2026-12-22" || d.Coverage == nil || *d.Coverage <= 0 {
		t.Fatalf("同步完成后按当天：页头 %s，全市场日线 %+v", res.Expected, d)
	}
	if idx := healthDomain(t, res, job.HealthDomainCNIndices); idx.Expected != "2026-12-21" {
		t.Fatalf("其余各行仍按宽限，不提前报缺：%+v", idx)
	}
}

func TestHealthStockDate(t *testing.T) {
	at := func(d, hh, mm int) time.Time { return time.Date(2026, 12, d, hh, mm, 0, 0, ds.Shanghai) }
	for _, c := range []struct {
		name        string
		now, synced time.Time
		want        string
	}{
		{"没有记录", at(22, 18, 21), time.Time{}, "2026-12-21"},
		{"最近成功的是昨天", at(22, 18, 21), at(21, 18, 2), "2026-12-21"},
		{"当天盘中手动同步过", at(22, 16, 0), at(22, 11, 0), "2026-12-21"},
		{"当天已同步", at(22, 18, 21), at(22, 18, 2), "2026-12-22"},
		{"过了宽限仍没同步", at(22, 18, 31), at(21, 18, 2), "2026-12-22"},
		{"周六手动同步", at(26, 17, 0), at(26, 16, 0), "2026-12-25"},
	} {
		if got := (job.HealthCalendar{}).HealthStockDate(c.now, c.synced); got != c.want {
			t.Errorf("%s：%s，应为 %s", c.name, got, c.want)
		}
	}
}
