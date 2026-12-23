package job

import (
	"context"

	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

// 推送渠道状态。页面上“设了告警却没有渠道”的提示只认这一处判断（GET /api/notify/status），各页不再自己数渠道。
const (
	ChannelsNone     = "none"     // 一个渠道都没有
	ChannelsDisabled = "disabled" // 有渠道，但都停用了
	ChannelsBroken   = "broken"   // 有启用的渠道，但都发不了（通知插件已卸载、必填项缺失）
	ChannelsFailing  = "failing"  // 配置齐全，但每个能用的渠道最近一次都没发出去（Webhook 失效、对方报错）
	ChannelsReady    = "ready"    // 至少一个启用的渠道能发
)

// NotifyStatus 是推送渠道的可用情况，不含任何渠道配置。
type NotifyStatus struct {
	State  string `json:"state"`
	Usable int    `json:"usable"` // 启用且能发的渠道数
	// OpsAlerts 是运维告警开关：关着时 SendAlert 的消息（Polymarket 提案、断流等）有渠道也不发。
	OpsAlerts bool `json:"opsAlerts"`
}

// ChannelUsable 判断渠道能不能发消息，与 SendTo 同一口径：已启用，且插件在、配置齐全（notify.Build 成功）。
// 只看配置，不联网；Webhook 失效这类要真发过才知道，见 Status 里的 ChannelsFailing。
func (p *Pusher) ChannelUsable(c store.NotifyChannel) bool {
	if !c.Enabled {
		return false
	}
	_, err := notify.Build(c.Kind, c.Config, p.getEnv())
	return err == nil
}

// Status 汇总渠道可用情况。
func (p *Pusher) Status(ctx context.Context) (NotifyStatus, error) {
	st := NotifyStatus{State: ChannelsNone}
	ops, err := p.on(ctx, SettingOpsAlerts)
	if err != nil {
		return st, err
	}
	st.OpsAlerts = ops
	all, err := p.store.NotifyChannels(ctx)
	if err != nil {
		return st, err
	}
	failing, err := p.store.FailingChannels(ctx)
	if err != nil {
		return st, err
	}
	enabled, bad := 0, 0
	for _, c := range all {
		if c.Enabled {
			enabled++
		}
		if p.ChannelUsable(c) {
			st.Usable++
			if failing[c.ID] {
				bad++
			}
		}
	}
	switch {
	case st.Usable > 0 && bad == st.Usable:
		st.State = ChannelsFailing
	case st.Usable > 0:
		st.State = ChannelsReady
	case enabled > 0:
		st.State = ChannelsBroken
	case len(all) > 0:
		st.State = ChannelsDisabled
	}
	return st, nil
}
