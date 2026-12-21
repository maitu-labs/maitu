package web

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v7 W1：数据健康“今日例行同步”。12-21 17:30 的极速同步部分失败（10 年国债、两融、流通市值没取到）、17:32 的全市场日线
// 因通达信证券清单 EOF 失败，可数据健康页要到 18:30（应有日期按 3 小时宽限换日）之后才会说日线落后，这一个小时里只看到
// 一条“成交额可疑”，没有地方能重试。这一行直接读今天的任务记录：哪一步没成功、调度什么时候自动重试，并给“立即重试同步”。

const (
	healthDomainDailySync = "schedule.today"
	dailySyncStart        = 17*60 + 30 // 交易日例行同步开始时刻（分钟，北京时间）
	dailySyncDeadline     = 22 * 60
	fastSyncJob           = "sync-fast"
	fullStocksJob         = "breadth" // 增量全市场日线（全量重算是 breadth-backfill，不算例行同步）
)

var ipPortPattern = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)

func (s *Server) dailySyncHealth(ctx context.Context, now time.Time) job.HealthDomain {
	local := now.In(ds.Shanghai)
	trading := true
	if open, err := s.store.IsTradingDay(ctx, local.Format(time.DateOnly)); err == nil {
		trading = open
	}
	jobs, err := s.store.RecentJobs(ctx, 40)
	if err != nil {
		return readFailure(healthDomainDailySync, "今日例行同步", job.HealthGroupCore, err)
	}
	return dailySyncDomain(jobs, now, trading)
}

// dailySyncDomain（纯函数）：jobs 是最近的任务记录（新的在前）。
func dailySyncDomain(jobs []store.JobRun, now time.Time, trading bool) job.HealthDomain {
	d := job.HealthDomain{Domain: healthDomainDailySync, Label: "今日例行同步", Group: job.HealthGroupCore,
		Affects: []string{"温度计得分", "全市场日线", "今日页", "成交额对比"}}
	local := now.In(ds.Shanghai)
	today := local.Format(time.DateOnly)
	d.Latest = today
	minute := local.Hour()*60 + local.Minute()
	if !trading {
		d.Status, d.Detail = job.HealthIdle, "今天休市，不跑例行同步"
		return d
	}
	if minute < dailySyncStart {
		d.Status, d.Detail = job.HealthIdle, "交易日 17:30 起跑例行同步（先核心指标与自选，再全市场日线）"
		return d
	}
	fast, full := latestTodayJob(jobs, fastSyncJob, today), latestTodayJob(jobs, fullStocksJob, today)
	if fast == nil {
		d.Status, d.Detail = job.HealthIdle, "今天的例行同步还没有记录（服务以 -schedule=false 运行时不会自动同步）"
		return d
	}
	var issues []string
	var running []string
	var recover []string
	switch fast.Status {
	case "running":
		running = append(running, "极速同步进行中")
	case "partial", "failed":
		issues = append(issues, fmt.Sprintf("极速同步（%s）%s", jobClock(fast.StartedAt), jobPlain(fast.Detail, "没有全部成功")))
		d.Fix = &job.HealthFix{Action: "sync.fast", Label: "立即重试同步", Estimate: "约 10–30 秒"}
		recover = append(recover, fmt.Sprintf("调度每 30 分钟自动重试，最多 %d 次（22:00 截止）", job.FastPartialMaxRetries))
	}
	switch {
	case full == nil:
		if fast.Status != "running" {
			running = append(running, "全市场日线排队中（极速同步完成后约 2 分钟开始）")
		}
	case full.Status == "running":
		running = append(running, fmt.Sprintf("全市场日线同步中（%s 开始）", jobClock(full.StartedAt)))
	case full.Status == "failed" || full.Status == "partial":
		issues = append(issues, fmt.Sprintf("全市场日线（%s）%s", jobClock(full.StartedAt), jobPlain(full.Detail, "没有全部成功")))
		if d.Fix == nil {
			d.Fix = &job.HealthFix{Action: "sync.stocks", Label: "立即重试全市场同步", Estimate: "约 30–60 分钟（后台进行）"}
		}
		if minute < dailySyncDeadline {
			recover = append(recover, "全市场日线 30 分钟后自动重试，最多 4 次（22:00 截止）")
		}
	}
	if len(issues) > 0 {
		d.Status = job.HealthPartial
		d.Detail = strings.Join(append(issues, running...), "；")
		d.Recover = strings.Join(recover, "；")
		raw := fast.Detail
		if full != nil && (full.Status == "failed" || full.Status == "partial") {
			raw = full.Detail
		}
		if raw != "" {
			d.LastError = &job.HealthError{Plain: d.Detail, Raw: job.SanitizeError(ipPortPattern.ReplaceAllString(raw, "[地址]"))}
		}
		return d
	}
	d.Status = job.HealthOK
	if len(running) > 0 {
		d.Detail = strings.Join(running, "；")
		return d
	}
	d.Detail = fmt.Sprintf("今天的例行同步已完成：极速同步 %s，全市场日线 %s", jobClock(fast.FinishedAt), jobClock(full.FinishedAt))
	return d
}

// latestTodayJob：今天（北京时间）15:00 以后开始的、名为 name 的最近一条任务。
func latestTodayJob(jobs []store.JobRun, name, today string) *store.JobRun {
	for i := range jobs {
		j := &jobs[i]
		if j.Job != name {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, j.StartedAt)
		if err != nil {
			continue
		}
		local := t.In(ds.Shanghai)
		if local.Format(time.DateOnly) == today && local.Hour() >= 15 {
			return j
		}
	}
	return nil
}

func jobClock(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return "—"
	}
	return t.In(ds.Shanghai).Format("15:04")
}

// jobPlain 取任务说明的白话部分：“证券清单不可用，已保留本地日线：tdx: … EOF” 只留冒号前（原文放悬停）；
// “部分失败：中国10年期国债收益率, 两融融资买入额” 这种冒号后也是白话的整句保留。去掉地址；没有说明时用 fallback。
func jobPlain(detail, fallback string) string {
	detail = strings.TrimSpace(strings.SplitN(detail, "\n", 2)[0])
	if head, rest, ok := strings.Cut(detail, "："); ok && strings.Contains(rest, ":") {
		detail = head
	}
	detail = ipPortPattern.ReplaceAllString(detail, "[地址]")
	if detail == "" {
		return fallback
	}
	return detail
}
