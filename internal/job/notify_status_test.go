package job

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"

	_ "market-thermometer/internal/notify/wecom"
)

func TestPusherStatus(t *testing.T) {
	good := map[string]string{"webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test"}
	on := store.NotifyChannel{Kind: "wecom", Name: "好", Config: good, Enabled: true}
	off := store.NotifyChannel{Kind: "wecom", Name: "停用", Config: good}
	gone := store.NotifyChannel{Kind: "removed-plugin", Name: "插件没了", Config: map[string]string{}, Enabled: true}
	empty := store.NotifyChannel{Kind: "wecom", Name: "没填地址", Config: map[string]string{}, Enabled: true}
	for _, tc := range []struct {
		name     string
		channels []store.NotifyChannel
		state    string
		usable   int
	}{
		{"没有渠道", nil, ChannelsNone, 0},
		{"全部停用", []store.NotifyChannel{off, off}, ChannelsDisabled, 0},
		{"插件已卸载", []store.NotifyChannel{gone, off}, ChannelsBroken, 0},
		{"缺必填项", []store.NotifyChannel{empty}, ChannelsBroken, 0},
		{"有一个能用", []store.NotifyChannel{gone, off, on}, ChannelsReady, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			for _, c := range tc.channels {
				if _, err := st.SaveNotifyChannel(ctx, c); err != nil {
					t.Fatal(err)
				}
			}
			p := NewPusher(st, notify.Env{HTTP: http.DefaultClient, Proxy: http.DefaultClient}, market.CN)
			got, err := p.Status(ctx)
			if err != nil || got.State != tc.state || got.Usable != tc.usable || got.OpsAlerts {
				t.Fatalf("got %+v %v, want %s/%d", got, err, tc.state, tc.usable)
			}
			if err := st.SetSetting(ctx, SettingOpsAlerts, "on"); err != nil {
				t.Fatal(err)
			}
			if got, err = p.Status(ctx); err != nil || !got.OpsAlerts {
				t.Fatalf("ops alerts: %+v %v", got, err)
			}
		})
	}
}
