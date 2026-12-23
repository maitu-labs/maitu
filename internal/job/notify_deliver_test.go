package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// scriptNotifier 按渠道配置的 id 取脚本：每次发送弹出一个结果，用完后都成功。
var scripts struct {
	sync.Mutex
	errs map[string][]error
	got  map[string][]notify.Message
	hook func(id string) // 每次发送前调用（不持锁）
}

type scriptNotifier struct{ id string }

func (n scriptNotifier) Send(_ context.Context, m notify.Message) error {
	scripts.Lock()
	hook := scripts.hook
	scripts.Unlock()
	if hook != nil {
		hook(n.id)
	}
	scripts.Lock()
	defer scripts.Unlock()
	if q := scripts.errs[n.id]; len(q) > 0 {
		scripts.errs[n.id] = q[1:]
		if q[0] != nil {
			return q[0]
		}
	}
	scripts.got[n.id] = append(scripts.got[n.id], m)
	return nil
}

func init() {
	scripts.errs, scripts.got = map[string][]error{}, map[string][]notify.Message{}
	notify.Register(notify.Kind{Name: "script", New: func(cfg map[string]string, _ notify.Env) (notify.Notifier, error) {
		return scriptNotifier{cfg["id"]}, nil
	}, Fields: []notify.Field{{Key: "id", Label: "id"}, {Key: "webhook", Label: "Webhook", Secret: true}}})
}

func received(id string) int {
	scripts.Lock()
	defer scripts.Unlock()
	return len(scripts.got[id])
}

type deliverEnv struct {
	st       *store.Store
	p        *Pusher
	now      time.Time
	failures int
}

func newDeliverEnv(t *testing.T) *deliverEnv {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &deliverEnv{st: st, now: time.Date(2026, 12, 22, 22, 0, 0, 0, time.UTC)}
	e.p = e.newPusher()
	return e
}

// newPusher 模拟重启：同一个库，新的 Pusher。
func (e *deliverEnv) newPusher() *Pusher {
	p := NewPusher(e.st, notify.Env{}, market.CN)
	p.now = func() time.Time { return e.now }
	p.SetOnFailure(func() { e.failures++ })
	return p
}

func (e *deliverEnv) channel(t *testing.T, name string, errs ...error) (int64, string) {
	t.Helper()
	id := t.Name() + "/" + name
	scripts.Lock()
	scripts.errs[id], scripts.got[id] = errs, nil
	scripts.Unlock()
	ch, err := e.st.SaveNotifyChannel(context.Background(), store.NotifyChannel{Kind: "script", Name: name, Config: map[string]string{"id": id, "webhook": "https://hook.example/SECRET-TOKEN"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return ch, id
}

// drain 把到点的消息都发一遍（RunDeliveries 一轮的内容，不起 goroutine、不等真实时间）。
func (e *deliverEnv) drain(t *testing.T) {
	t.Helper()
	ids, err := e.st.DueDeliveryChannels(context.Background(), e.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		e.p.drainChannel(context.Background(), id)
	}
}

func (e *deliverEnv) record(t *testing.T, channel int64) store.NotifyDelivery {
	t.Helper()
	rows, err := e.st.RecentDeliveries(context.Background(), 50, e.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ChannelID == channel {
			return r
		}
	}
	t.Fatalf("no record for channel %d: %+v", channel, rows)
	return store.NotifyDelivery{}
}

func alertOut(e *deliverEnv, key string) Outgoing {
	return Outgoing{Key: key, Category: NotifyAlert, At: e.now, Message: notify.Message{Title: alertPushTitle, Lines: []string{"苹果 AAPL，价格 $300"}}}
}

var errHTTP500 = &notify.SendError{Msg: "HTTP 500", Detail: `{"error":"boom"}`, Retry: true}

// 终审现象：第一次回 500 就丢。现在要重试到成功，另一个已成功的渠道不重发。
func TestDeliveryRetriesOnlyFailedChannel(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	bad, badID := e.channel(t, "先坏后好", errHTTP500, errHTTP500)
	good, goodID := e.channel(t, "一直好")
	if err := e.p.Enqueue(ctx, alertOut(e, "alert:1")); err != nil {
		t.Fatal(err)
	}
	e.drain(t)
	r := e.record(t, bad)
	if r.Status != store.DeliveryPending || r.Attempts != 1 || r.Error != "HTTP 500" || r.Detail != `{"error":"boom"}` || r.NextAt != e.now.Add(10*time.Second).UnixMilli() {
		t.Fatalf("after first failure: %+v", r)
	}
	if r := e.record(t, good); r.Status != store.DeliverySent || !strings.Contains(r.Title, "AAPL") {
		t.Fatalf("good channel: %+v", r)
	}
	e.now = e.now.Add(9 * time.Second)
	e.drain(t) // 没到点，不发
	if r := e.record(t, bad); r.Attempts != 1 {
		t.Fatalf("retried too early: %+v", r)
	}
	e.now = e.now.Add(time.Second)
	e.drain(t)
	if r := e.record(t, bad); r.Attempts != 2 || r.NextAt != e.now.Add(30*time.Second).UnixMilli() {
		t.Fatalf("second failure should back off longer: %+v", r)
	}
	e.now = e.now.Add(30 * time.Second)
	e.drain(t)
	if r := e.record(t, bad); r.Status != store.DeliverySent || r.Attempts != 3 || r.Error != "" || r.Detail != "" {
		t.Fatalf("not recovered: %+v", r)
	}
	// 同一条再登记也不重发
	if err := e.p.Enqueue(ctx, alertOut(e, "alert:1")); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(time.Hour)
	e.drain(t)
	if received(badID) != 1 || received(goodID) != 1 || e.failures != 0 {
		t.Fatalf("received bad=%d good=%d failures=%d", received(badID), received(goodID), e.failures)
	}
}

func TestDeliveryPermanentErrorNotRetried(t *testing.T) {
	e := newDeliverEnv(t)
	ch, _ := e.channel(t, "地址错", &notify.SendError{Msg: "飞书返回错误 19001：https://hook.example/SECRET-TOKEN invalid"})
	res, err := e.p.Deliver(context.Background(), alertOut(e, "alert:1"))
	if err != nil || len(res) != 1 || res[0].Error == "" || res[0].Retrying {
		t.Fatalf("result: %+v %v", res, err)
	}
	r := e.record(t, ch)
	if r.Status != store.DeliveryFailed || r.Attempts != 1 || e.failures != 1 {
		t.Fatalf("record: %+v failures=%d", r, e.failures)
	}
	if strings.Contains(r.Error, "SECRET-TOKEN") {
		t.Fatalf("webhook leaked into record: %q", r.Error)
	}
}

// 一直失败：告警 10 分钟后放弃，次数有限，写清原因并提示一次。
func TestDeliveryGivesUpAfterTTL(t *testing.T) {
	e := newDeliverEnv(t)
	errs := make([]error, 50)
	for i := range errs {
		errs[i] = errHTTP500
	}
	ch, id := e.channel(t, "一直坏", errs...)
	start := e.now
	if err := e.p.Enqueue(context.Background(), alertOut(e, "alert:1")); err != nil {
		t.Fatal(err)
	}
	for range 3600 {
		e.drain(t)
		e.now = e.now.Add(time.Second)
	}
	r := e.record(t, ch)
	if r.Status != store.DeliveryFailed || r.Attempts != 6 || !strings.Contains(r.Error, "HTTP 500") || !strings.Contains(r.Error, "不再重试") {
		t.Fatalf("record: %+v", r)
	}
	if took := time.UnixMilli(r.UpdatedAt).Sub(start); took > 10*time.Minute {
		t.Fatalf("gave up after %v", took)
	}
	if received(id) != 0 || e.failures != 1 {
		t.Fatalf("received=%d failures=%d", received(id), e.failures)
	}
}

// 简报时限长：退避表用完后按最后一档继续试，到时限才放弃。
func TestDeliveryLongTTLKeepsTrying(t *testing.T) {
	e := newDeliverEnv(t)
	errs := make([]error, 50)
	for i := range errs {
		errs[i] = errHTTP500
	}
	ch, _ := e.channel(t, "一直坏", errs...)
	start := e.now
	if err := e.p.Enqueue(context.Background(), Outgoing{Key: "daily:1", Category: NotifyDaily, Message: notify.Message{Title: "收盘简报"}}); err != nil {
		t.Fatal(err)
	}
	for range 5 * 360 {
		e.drain(t)
		e.now = e.now.Add(10 * time.Second)
	}
	r := e.record(t, ch)
	took := time.UnixMilli(r.UpdatedAt).Sub(start)
	if r.Status != store.DeliveryFailed || r.Attempts <= len(deliveryBackoff)+1 || took < 3*time.Hour+30*time.Minute || took > 4*time.Hour {
		t.Fatalf("gave up after %v: %+v", took, r)
	}
}

// 每日这一类不晚于当天的调度截止，免得半夜才推到手机上；告警不受影响。
func TestDailyExpiryCappedAtScheduleDeadline(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 22, h, m, 0, 0, ds.Shanghai) }
	for _, tc := range []struct {
		name, category string
		now, want      time.Time
	}{
		{"17:30 入队", NotifyDaily, at(17, 30), at(21, 30)},
		{"21:30 重新入队", NotifyDaily, at(21, 30), at(22, 0)},
		{"降级日 22:00 才发", NotifyDaily, at(22, 0), at(22, 10)},
		{"策略信号同样封顶", NotifyStrategy, at(20, 0), at(22, 0)},
		{"告警不封顶", NotifyAlert, at(23, 55), at(23, 55).Add(10 * time.Minute)},
	} {
		if got := e.p.expiry(ctx, Outgoing{Category: tc.category}, tc.now); !got.Equal(tc.want) {
			t.Errorf("%s: %v want %v", tc.name, got.In(ds.Shanghai), tc.want)
		}
	}
	if err := e.st.SetSetting(ctx, SettingScheduleDeadline, "20:30"); err != nil {
		t.Fatal(err)
	}
	if got := e.p.expiry(ctx, Outgoing{Category: NotifyDaily}, at(19, 0)); !got.Equal(at(20, 30)) {
		t.Errorf("custom deadline: %v", got.In(ds.Shanghai))
	}
}

// 前一个渠道刚发成功进程就没了：后面的渠道已经有记录，重启后补发，前一个不重发。
func TestDeliverToRecordsAllChannelsFirst(t *testing.T) {
	e := newDeliverEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, firstID := e.channel(t, "先发")
	second, secondID := e.channel(t, "后发")
	scripts.Lock()
	scripts.hook = func(id string) {
		if id == firstID {
			if r := e.record(t, second); r.Status != store.DeliveryPending || r.Attempts != 0 {
				t.Errorf("second channel not recorded before the first send: %+v", r)
			}
			cancel() // 模拟这时关停
		}
	}
	scripts.Unlock()
	t.Cleanup(func() { scripts.Lock(); scripts.hook = nil; scripts.Unlock() })
	res, err := e.p.Deliver(ctx, alertOut(e, "daily:1"))
	if err != nil || len(res) != 2 || res[0].Error != "" || !res[1].Retrying {
		t.Fatalf("results: %+v %v", res, err)
	}
	e.p = e.newPusher()
	e.now = e.now.Add(2 * time.Minute)
	e.drain(t)
	if received(firstID) != 1 || received(secondID) != 1 {
		t.Fatalf("first=%d second=%d", received(firstID), received(secondID))
	}
}

// “消息里带链接”默认开；关掉后不带，已经排着队的也不带。
func TestDeliveryLinkSwitch(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	_, id := e.channel(t, "群", nil, errHTTP500)
	out := alertOut(e, "alert:1")
	out.Message.Link = notify.Link{Text: "打开苹果", URL: "https://mt.example.com/#/us?code=AAPL"}
	if _, err := e.p.Deliver(ctx, out); err != nil {
		t.Fatal(err)
	}
	out.Key = "alert:2"
	if res, _ := e.p.Deliver(ctx, out); !res[0].Retrying {
		t.Fatalf("want retrying: %+v", res)
	}
	if err := e.st.SetSetting(ctx, SettingLinks, "off"); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(time.Minute)
	e.drain(t)
	scripts.Lock()
	defer scripts.Unlock()
	got := scripts.got[id]
	if len(got) != 2 || got[0].Link.URL == "" || got[1].Link.URL != "" || strings.Contains(got[1].Markdown(), "mt.example.com") {
		t.Fatalf("messages: %+v", got)
	}
}

// 重启：等待重试的接着发；停机太久过了时限的放弃；发送途中没了的不重发。
func TestDeliverySurvivesRestart(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	ch, id := e.channel(t, "群", errHTTP500, errHTTP500)
	if res, _ := e.p.Deliver(ctx, alertOut(e, "alert:1")); !res[0].Retrying {
		t.Fatalf("want retrying: %+v", res)
	}
	e.p = e.newPusher()
	e.now = e.now.Add(time.Minute)
	e.drain(t) // 第二次仍失败
	e.now = e.now.Add(time.Minute)
	e.drain(t)
	if r := e.record(t, ch); r.Status != store.DeliverySent || received(id) != 1 {
		t.Fatalf("not resumed: %+v", r)
	}

	if err := e.p.Enqueue(ctx, alertOut(e, "alert:2")); err != nil {
		t.Fatal(err)
	}
	e.p = e.newPusher()
	e.now = e.now.Add(11 * time.Minute)
	e.drain(t)
	if r := e.record(t, ch); r.Status != store.DeliveryFailed || !strings.Contains(r.Error, "超过有效时间") || r.Attempts != 0 || received(id) != 1 {
		t.Fatalf("stale alert should be dropped: %+v received=%d", r, received(id))
	}

	if err := e.p.Enqueue(ctx, alertOut(e, "alert:3")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.ClaimDelivery(ctx, ch, e.now, e.now.Add(deliveryLease)); err != nil { // 认领后进程没了
		t.Fatal(err)
	}
	if lost, err := e.st.FailLostDeliveries(ctx, lostReason, e.now.Add(30*time.Second)); err != nil || len(lost) != 0 {
		t.Fatalf("lease still valid: %+v %v", lost, err)
	}
	e.now = e.now.Add(2 * time.Minute)
	if lost, err := e.st.FailLostDeliveries(ctx, lostReason, e.now); err != nil || len(lost) != 1 {
		t.Fatalf("lost: %+v %v", lost, err)
	}
	e.drain(t)
	if received(id) != 1 {
		t.Fatalf("in-flight message resent: %d", received(id))
	}
}

func TestDeliveryChannelGoneOrDisabled(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	gone, _ := e.channel(t, "删掉", errHTTP500)
	off, offID := e.channel(t, "停用", errHTTP500)
	if _, err := e.p.Deliver(ctx, alertOut(e, "alert:1")); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteNotifyChannel(ctx, gone); err != nil {
		t.Fatal(err)
	}
	c, _ := e.st.NotifyChannel(ctx, off)
	c.Enabled = false
	if _, err := e.st.SaveNotifyChannel(ctx, c); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(time.Minute)
	e.drain(t)
	if r := e.record(t, gone); r.Status != store.DeliveryFailed || r.Error != "渠道已删除" {
		t.Fatalf("gone: %+v", r)
	}
	if r := e.record(t, off); r.Status != store.DeliveryFailed || r.Error != "渠道已停用" || received(offID) != 0 {
		t.Fatalf("disabled: %+v", r)
	}
}

// 测试消息只发一次，失败不重试也不触发站内提示。
func TestDeliveryTestMessageOnce(t *testing.T) {
	e := newDeliverEnv(t)
	ch, _ := e.channel(t, "群", errHTTP500)
	c, _ := e.st.NotifyChannel(context.Background(), ch)
	res := e.p.DeliverTo(context.Background(), []store.NotifyChannel{c}, Outgoing{Key: "test:1", Category: NotifyTest, Message: notify.Message{Title: "测试"}})
	if res[0].Error != "HTTP 500" || res[0].Detail == "" || res[0].Retrying || e.record(t, ch).Status != store.DeliveryFailed || e.failures != 0 {
		t.Fatalf("test send: %+v %+v", res, e.record(t, ch))
	}
	if failed, err := e.st.FailedDeliveries(context.Background(), e.now.Add(-time.Hour), 10); err != nil || len(failed) != 0 {
		t.Fatalf("test failure should not notify: %+v %v", failed, err)
	}
}

// 渠道最近一次没发出去 → failing；测试发成功就恢复；还有别的渠道能发时不算。
func TestPusherStatusFailing(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	state := func() string {
		t.Helper()
		st, err := e.p.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st.State
	}
	ch, _ := e.channel(t, "群", errHTTP500, errors.New("地址失效"))
	if got := state(); got != ChannelsReady {
		t.Fatalf("never sent: %s", got)
	}
	if _, err := e.p.Deliver(ctx, alertOut(e, "alert:1")); err != nil || state() != ChannelsReady {
		t.Fatalf("still retrying: %s %v", state(), err)
	}
	e.now = e.now.Add(time.Minute)
	e.drain(t)
	if got := state(); got != ChannelsFailing {
		t.Fatalf("after giving up: %s", got)
	}
	c, _ := e.st.NotifyChannel(ctx, ch)
	e.p.DeliverTo(ctx, []store.NotifyChannel{c}, Outgoing{Key: "test:1", Category: NotifyTest, Message: notify.Message{Title: "测试"}})
	if got := state(); got != ChannelsReady {
		t.Fatalf("after a good test: %s", got)
	}
}

// 真正跑起来的发送循环：入队后马上发，关停能退出。
func TestRunDeliveries(t *testing.T) {
	e := newDeliverEnv(t)
	e.p.now = time.Now
	e.now = time.Now()
	_, id := e.channel(t, "群")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.p.RunDeliveries(ctx) }()
	for i := range 3 {
		if err := e.p.Enqueue(ctx, alertOut(e, fmt.Sprintf("alert:%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); received(id) < 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("received %d", received(id))
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunDeliveries did not stop")
	}
}

// 收盘简报走同一条路：连不上时排队重试，不报错、不重复；全部渠道都不能重试时报错，下次调用再发。
func TestSendResearchBriefRetryAndAgain(t *testing.T) {
	e, ctx := newDeliverEnv(t), context.Background()
	_, id := e.channel(t, "群", errHTTP500, errors.New("签名错"))
	msg := notify.Message{Title: "盘后投研简报"}
	if err := e.p.SendResearchBrief(ctx, "2026-12-22", msg); err != nil {
		t.Fatalf("retrying should not be an error: %v", err)
	}
	if err := e.p.SendResearchBrief(ctx, "2026-12-22", msg); err != nil || received(id) != 0 {
		t.Fatalf("pending brief sent twice: %v", err)
	}
	e.now = e.now.Add(time.Minute)
	e.drain(t) // 不能重试的错误：放弃
	if err := e.p.SendResearchBrief(ctx, "2026-12-22", msg); err != nil || received(id) != 1 {
		t.Fatalf("brief should be resent after giving up: %v received=%d", err, received(id))
	}
	if err := e.p.SendResearchBrief(ctx, "2026-12-22", msg); err != nil || received(id) != 1 {
		t.Fatalf("brief duplicated: %v received=%d", err, received(id))
	}
}

// 与 web/src/alertTargetModel.test.mjs 的 alertTargetHref 用例一致。
func TestSecurityLink(t *testing.T) {
	p := NewPusher(nil, notify.Env{}, market.CN)
	if l := p.SecurityLink("stock", "600519", "贵州茅台"); l.URL != "" {
		t.Fatalf("no access URL: %+v", l)
	}
	p.SetAccessURL(func() string { return "https://mt.example.com" })
	for _, tc := range []struct{ kind, code, want string }{
		{"stock", "600519", "#/watch?kind=stock&code=600519"},
		{"fund", "510300", "#/watch?kind=fund&code=510300"},
		{"crypto", "BTCUSDT", "#/markets/crypto?symbol=BTCUSDT"},
		{"us", "BRK.B", "#/us?code=BRK.B"},
		{"stock", "AAPL", ""}, {"us", "a b", ""}, {"composite", "我的告警", ""}, {"", "", ""},
	} {
		want := ""
		if tc.want != "" {
			want = "https://mt.example.com/" + tc.want
		}
		if got := p.SecurityLink(tc.kind, tc.code, "").URL; got != want {
			t.Errorf("%s %s: %q want %q", tc.kind, tc.code, got, want)
		}
	}
	same := store.CompositeAlert{Conditions: []store.AlertCondition{{Kind: "stock", Code: "600519"}, {Kind: "stock", Code: "600519"}}}
	if k, c := compositeTarget(same); k != "stock" || c != "600519" {
		t.Fatalf("same target: %s %s", k, c)
	}
	same.Conditions[1].Code = "000001"
	if k, c := compositeTarget(same); k != "" || c != "" {
		t.Fatalf("mixed target: %s %s", k, c)
	}
}
