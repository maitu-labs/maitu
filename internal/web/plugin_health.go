package web

import (
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
)

// 数据健康页的“插件”行（插件协议 v2）：每个声明了协议 v2 且已启用的外部插件一行，状态来自最近一次 health.check
// 与标准错误码引起的冷却；因主程序版本不够而没有挂载的已安装插件也各占一行，说明要先升级主程序。
// 这里只读内存里的结果，不阻塞页面；同时在后台补查一次，下次打开时就是新结果。

var pluginRoleAffects = map[plugin.Kind]string{
	plugin.KindMarket: "海外行情", plugin.KindDataset: "专题数据", plugin.KindNews: "快讯",
	plugin.KindStock: "全市场日线", plugin.KindMetric: "指标", plugin.KindCrypto: "加密行情",
	plugin.KindPrediction: "预测市场", plugin.KindFund: "基金净值", plugin.KindNotifier: "消息通知",
}

func pluginHealthDomains() []job.HealthDomain {
	ext.RefreshHealthAsync()
	var out []job.HealthDomain
	for _, ph := range ext.HealthSnapshot() {
		if d, ok := pluginHealthDomain(ph.Manifest, ph.Status); ok {
			out = append(out, d)
		}
	}
	for _, inc := range ext.IncompatiblePlugins() {
		out = append(out, job.HealthDomain{
			Domain: "plugin:" + inc.ID, Label: "插件：" + orLabel(inc.Label, inc.ID), Group: job.HealthGroupOther,
			Status: job.HealthPartial, Affects: []string{}, Detail: inc.Reason + "（已安装，暂未启用）",
		})
	}
	return out
}

func pluginHealthDomain(m plugin.Manifest, st ext.Status) (job.HealthDomain, bool) {
	if m.Protocol() < plugin.ProtocolV2 || st.Disabled {
		return job.HealthDomain{}, false
	}
	d := job.HealthDomain{Domain: "plugin:" + m.ID(), Label: "插件：" + orLabel(m.Label, m.Name), Group: job.HealthGroupOther,
		Source: m.Name + " " + m.Version, Affects: []string{}}
	for _, role := range m.Roles() {
		if a := pluginRoleAffects[role]; a != "" {
			d.Affects = append(d.Affects, a)
		}
	}
	h := st.Health
	if h != nil && !h.CheckedAt.IsZero() {
		d.Latest = h.CheckedAt.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	switch {
	case st.NotConfigured != "" || h != nil && h.Error == "" && h.Status == ext.HealthNotConfigured:
		d.Status, d.Detail = job.HealthDisabled, "填写 Key 后启用"
		if msg := firstNonEmpty(st.NotConfigured, healthMessage(h)); msg != "" && msg != d.Detail {
			d.Detail += "（" + msg + "）"
		}
		return d, true
	case st.Protocol == 0:
		d.Status, d.Detail = job.HealthIdle, "插件还没有运行，第一次使用时启动，之后每分钟检查一次"
	case st.Protocol < plugin.ProtocolV2:
		d.Status, d.Detail = job.HealthIdle, "插件实际按协议 v1 运行，不报告健康状态"
	case st.CooldownUntil != "":
		d.Status, d.Detail = job.HealthPartial, "冷却中："+st.CooldownReason
		if until, err := time.Parse(time.RFC3339, st.CooldownUntil); err == nil {
			d.Detail += "，" + until.In(ds.Shanghai).Format("15:04") + " 后再试"
		}
	case h == nil:
		d.Status, d.Detail = job.HealthIdle, "等待第一次健康检查"
	case h.Error != "":
		d.Status, d.Detail = job.HealthPartial, "健康检查失败"
		d.LastError = job.NewHealthError(m.Name, h.Error, h.CheckedAt)
	case h.Status == ext.HealthOK:
		d.Status, d.Detail = job.HealthOK, h.Message
	case h.Status == ext.HealthDegraded:
		d.Status, d.Detail = job.HealthPartial, firstNonEmpty(h.Message, "部分上游异常")
	default: // down
		d.Status, d.Detail = job.HealthMissing, firstNonEmpty(h.Message, "上游全部不可用")
	}
	if len(st.Unauthorized) > 0 || h != nil && len(h.Unauthorized) > 0 {
		var list []string
		list = append(list, st.Unauthorized...)
		if h != nil {
			for _, u := range h.Unauthorized {
				if !slices.Contains(list, u) {
					list = append(list, u)
				}
			}
		}
		sep := ""
		if d.Detail != "" {
			sep = "；"
		}
		d.Detail += sep + "未获授权：" + strings.Join(list, "、")
	}
	return d, true
}

func healthMessage(h *ext.HealthState) string {
	if h == nil {
		return ""
	}
	return h.Message
}

func orLabel(label, fallback string) string {
	if label != "" {
		return label
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
