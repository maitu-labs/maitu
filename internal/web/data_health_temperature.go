package web

import (
	"context"
	"fmt"
	"strings"

	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

// v7 H3：数据健康“当日温度”。引擎在启用的维度缺两个及以上时既不出温度、也不标降级（Degraded 只表示缺一维），
// 以前调度会判成数据完整照常推送、页面也看不出今天没有温度。流通市值和两融同源同限速，要缺就一起缺，正是这种形态。
const healthDomainTemperature = "core.temperature"

func (s *Server) temperatureHealth(ctx context.Context, expected string) (job.HealthDomain, bool) {
	p, err := s.store.ActiveParams(ctx, s.now())
	if err != nil || expected == "" {
		return job.HealthDomain{}, false
	}
	days, err := s.store.Scores(ctx, market.CN.ID, p.Version(), expected, "")
	if err != nil {
		return job.HealthDomain{}, false
	}
	day, ok := temperatureDay(days, expected)
	if !ok {
		return job.HealthDomain{}, false // 当天还没有分数行：缺的是收盘价等，由各输入行报
	}
	return temperatureDomain(day, p.Weights), true
}

// temperatureDay（纯函数）：days 是 expected 起的分数，按日期升序。应有日期带 3 小时宽限，收盘后到 18:00 仍是前一交易日；
// 当天已经算出温度时就报当天的，还没算出时在宽限内仍看应有日期那天，不提前报缺。
func temperatureDay(days []engine.Day, expected string) (engine.Day, bool) {
	for i := len(days) - 1; i >= 0; i-- {
		if days[i].Date == expected || !engine.NoScore(days[i]) {
			return days[i], true
		}
	}
	return engine.Day{}, false
}

// temperatureDomain（纯函数）：day 是 temperatureDay 选出的那一天的分数。
func temperatureDomain(day engine.Day, weights [4]float64) job.HealthDomain {
	d := job.HealthDomain{Domain: healthDomainTemperature, Label: "当日温度", Group: job.HealthGroupCore, Latest: day.Date, Expected: day.Date,
		Affects: []string{"首页温度与仓位卡", "择时信号", "推送"}}
	missing := engine.MissingDims(day, weights)
	if !engine.NoScore(day) {
		d.Status = job.HealthOK
		d.Detail = fmt.Sprintf("%s 温度 %.1f°", day.Date, day.TS)
		switch {
		case len(missing) > 0:
			d.Detail += "（按降级计算：缺「" + strings.Join(missing, "、") + "」，只用其余维度）"
		case day.Degraded:
			d.Detail += "（按降级计算：市盈率用了备用估值）"
		}
		return d
	}
	why := "启用的维度缺两个及以上"
	if len(missing) > 0 {
		why = "缺「" + strings.Join(missing, "、") + "」维度"
	}
	d.Status = job.HealthPartial
	d.Detail = fmt.Sprintf("%s 的温度没算出：%s（缺两维及以上时不出温度，首页不显示温度、信号不武装）", day.Date, why)
	d.Fix = &job.HealthFix{Action: "sync.core", Label: "立即补数", Estimate: "约 1 分钟"}
	d.Recover = "补齐后自动重算；交易日例行同步每 30 分钟重试，22:00 截止"
	return d
}
