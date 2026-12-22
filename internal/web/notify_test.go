package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	_ "market-thermometer/internal/notify/dingtalk"
	"market-thermometer/internal/store"
	_ "market-thermometer/internal/strategy/thermometer"
)

func TestNotifyChannelsAPI(t *testing.T) {
	h, st := newTestServerStore(t)
	const origin = "http://mt.local"
	w := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, origin)
	cookies := w.Result().Cookies()

	const hook = "https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789"
	// 域名不在白名单 / 缺必填项：拒绝
	for _, body := range []string{
		`{"kind":"dingtalk","config":{"webhook":"https://evil.example.com/robot"}}`,
		`{"kind":"dingtalk","config":{}}`,
		`{"kind":"nope","config":{}}`,
	} {
		if w := do(h, "POST", "/api/notify/channels", body, cookies, origin); w.Code != 400 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	w = do(h, "POST", "/api/notify/channels", `{"kind":"dingtalk","name":"群","config":{"webhook":"`+hook+`","secret":"SECabcdefgh1234"},"enabled":true}`, cookies, origin)
	if w.Code != 200 || strings.Contains(w.Body.String(), "abcdef0123456789") || strings.Contains(w.Body.String(), "SECabcdefgh1234") {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		ID     int64             `json:"id"`
		Config map[string]string `json:"config"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	// 列表同样打码
	w = do(h, "GET", "/api/notify", "", cookies, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "abcdef0123456789") || !strings.Contains(w.Body.String(), `"signals":false`) {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}

	// 提交打码值：保持原值；改名、停用生效
	upd, _ := json.Marshal(map[string]any{"kind": "dingtalk", "name": "群2", "config": created.Config, "enabled": false})
	if w := do(h, "PUT", "/api/notify/channels/"+itoa(created.ID), string(upd), cookies, origin); w.Code != 200 {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	c, err := st.NotifyChannel(context.Background(), created.ID)
	if err != nil || c.Config["webhook"] != hook || c.Config["secret"] != "SECabcdefgh1234" || c.Name != "群2" || c.Enabled {
		t.Fatalf("stored: %+v %v", c, err)
	}

	// 开关
	if w := do(h, "POST", "/api/notify/settings", `{"signals":true,"weekly":true}`, cookies, origin); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"signals":true`) || !strings.Contains(w.Body.String(), `"weekly":true`) {
		t.Fatalf("settings: %d %s", w.Code, w.Body)
	}

	if w := do(h, "DELETE", "/api/notify/channels/"+itoa(created.ID), "", cookies, origin); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/notify/channels/"+itoa(created.ID)+"/test", "", cookies, origin); w.Code != 404 {
		t.Fatalf("test deleted: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", "/api/notify/channels/abc", string(upd), cookies, origin); w.Code != 404 {
		t.Fatalf("bad id: %d %s", w.Code, w.Body)
	}
}

// 告警弹窗等处的提示只看 /api/notify/status：没有渠道 → 能用 → 停用，状态跟着变，且不带渠道配置。
func TestNotifyStatusAPI(t *testing.T) {
	h, _ := newTestServerStore(t)
	const origin = "http://mt.local"
	if w := do(h, "GET", "/api/notify/status", "", nil, ""); w.Code != 401 {
		t.Fatalf("anonymous: %d %s", w.Code, w.Body)
	}
	cookies := testAdminCookies(t, h)
	expect := func(step, state string, usable int, newsPush, ops bool) {
		t.Helper()
		w := do(h, "GET", "/api/notify/status", "", cookies, "")
		var got struct {
			State     string `json:"state"`
			Usable    int    `json:"usable"`
			OpsAlerts bool   `json:"opsAlerts"`
			NewsPush  bool   `json:"newsPush"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %s %v", step, w.Code, w.Body, err)
		}
		if got.State != state || got.Usable != usable || got.NewsPush != newsPush || got.OpsAlerts != ops {
			t.Fatalf("%s: %+v", step, got)
		}
		if strings.Contains(w.Body.String(), "webhook") || strings.Contains(w.Body.String(), "0123456789") {
			t.Fatalf("%s leaks channel config: %s", step, w.Body)
		}
	}
	expect("empty", "none", 0, false, false)

	const cfg = `"config":{"webhook":"https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789"}`
	w := do(h, "POST", "/api/notify/channels", `{"kind":"dingtalk","name":"群",`+cfg+`,"enabled":true}`, cookies, origin)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"usable":true`) {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	expect("enabled", "ready", 1, false, false)

	if w := do(h, "PATCH", "/api/config", `{"news":{"push":{"enabled":true}}}`, cookies, origin); w.Code != 200 {
		t.Fatalf("news push: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/notify/settings", `{"opsAlerts":true}`, cookies, origin); w.Code != 200 {
		t.Fatalf("ops alerts: %d %s", w.Code, w.Body)
	}
	expect("switches on", "ready", 1, true, true)

	if w := do(h, "PUT", "/api/notify/channels/"+itoa(created.ID), `{"kind":"dingtalk","name":"群","config":{},"enabled":false}`, cookies, origin); w.Code != 200 || !strings.Contains(w.Body.String(), `"usable":false`) {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	expect("disabled", "disabled", 0, true, true)
}

// 测试发送写进发送记录（不含正文），失败的测试不进“没发出去”的站内提示；真正外发的失败要进。
func TestNotifyDeliveriesAPI(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx, now := context.Background(), time.Now()
	add := func(key, category, status string) {
		t.Helper()
		d, _, err := st.AddDelivery(ctx, store.NotifyDelivery{Key: key, Category: category, ChannelID: 7, ChannelName: "群", Title: "标题 " + key, Message: `{"title":"正文"}`, Status: store.DeliverySending, Attempts: 1, CreatedAt: now.UnixMilli()}, false)
		if err != nil {
			t.Fatal(err)
		}
		d.Status, d.Error, d.UpdatedAt = status, "HTTP 500", now.UnixMilli()
		if err := st.FinishDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	add("alert:1", "alert", store.DeliveryFailed)
	add("test:1", "test", store.DeliveryFailed)
	w := do(h, "GET", "/api/notify/failures", "", cookies, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "alert:1") || strings.Contains(w.Body.String(), "test:1") || strings.Contains(w.Body.String(), "正文") {
		t.Fatalf("failures: %d %s", w.Code, w.Body)
	}
	add("test:2", "test", store.DeliverySent)
	if w := do(h, "GET", "/api/notify/failures", "", cookies, ""); !strings.Contains(w.Body.String(), `"okAt":{"7":`) {
		t.Fatalf("recovery time missing: %s", w.Body)
	}
	const origin = "http://mt.local"
	if w := do(h, "GET", "/api/notify", "", cookies, ""); !strings.Contains(w.Body.String(), `"links":true`) {
		t.Fatalf("links should default on: %s", w.Body)
	}
	if w := do(h, "POST", "/api/notify/settings", `{"links":false}`, cookies, origin); w.Code != 200 || !strings.Contains(w.Body.String(), `"links":false`) {
		t.Fatalf("links off: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/notify/settings", `{"links":true}`, cookies, origin); w.Code != 200 || !strings.Contains(w.Body.String(), `"links":true`) {
		t.Fatalf("links on: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/api/notify/failures", "", nil, ""); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	w = do(h, "GET", "/api/notify", "", cookies, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"deliveries":[{`) || !strings.Contains(w.Body.String(), "HTTP 500") || !strings.Contains(w.Body.String(), "test:1") {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
