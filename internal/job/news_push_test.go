package job

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakePushSend 是只记录不发送的假通知器；所有测试带超时，避免死锁。
type fakePushSend struct {
	mu   sync.Mutex
	sent []fakePushMessage
	err  string
}

type fakePushMessage struct {
	channelID int64
	msg       notify.Message
}

func (f *fakePushSend) send(_ context.Context, chs []store.NotifyChannel, o Outgoing) []ChannelResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ChannelResult, 0, len(chs))
	for _, ch := range chs {
		f.sent = append(f.sent, fakePushMessage{channelID: ch.ID, msg: o.Message})
		out = append(out, ChannelResult{ID: ch.ID, Name: ch.Name, Kind: ch.Kind, Error: f.err})
	}
	return out
}

func (f *fakePushSend) messages() []fakePushMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakePushMessage(nil), f.sent...)
}

func newTestNewsPusher(t *testing.T, st *store.Store, cfg config.NewsPush, fake *fakePushSend, channels []store.NotifyChannel, interest map[string]struct{}, now func() time.Time) *NewsPusher {
	t.Helper()
	p := NewNewsPusher(st, nil)
	p.channels = func(context.Context) ([]store.NotifyChannel, error) { return channels, nil }
	p.send = fake.send
	p.now = now
	p.SetConfig(func() config.NewsPush { return cfg })
	p.SetInterest(func(context.Context) map[string]struct{} { return interest })
	return p
}

func testPushChannels() []store.NotifyChannel {
	return []store.NotifyChannel{{ID: 1, Name: "测试渠道", Kind: "fake", Enabled: true}}
}

func enabledPushConfig() config.NewsPush {
	return config.NewsPush{Enabled: true, MinImportance: 3, WatchedMinImportance: 2}
}

func pushItem(id string, importance int, codes []string) ds.NewsItem {
	return ds.NewsItem{ID: id, Source: "wallstreetcn", TS: time.UnixMilli(2_000_000_000_000).UnixMilli(), Title: "突发 " + id, URL: "https://example.com/" + id, Codes: codes, Importance: importance, ClusterID: "news:" + id, Market: "global"}
}

func TestNewsPushTriggerBranches(t *testing.T) {
	cases := []struct {
		name       string
		importance int
		codes      []string
		interest   map[string]struct{}
		want       int
	}{
		{"重要度3无关联", 3, nil, nil, 1},
		{"重要度2关联自选", 2, []string{"600000"}, map[string]struct{}{"600000": {}}, 1},
		{"重要度2未关联", 2, []string{"600000"}, nil, 0},
		{"重要度1关联也不推", 1, []string{"600000"}, map[string]struct{}{"600000": {}}, 0},
		{"重要度0不推", 0, nil, nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			fake := &fakePushSend{}
			clock := time.UnixMilli(2_000_000_000_000)
			p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), tc.interest, func() time.Time { return clock })
			p.handle(context.Background(), pushItem("a", tc.importance, tc.codes))
			if got := len(fake.messages()); got != tc.want {
				t.Fatalf("发送条数=%d，期望 %d", got, tc.want)
			}
		})
	}
}

func TestNewsPushImportanceUpgradeTriggersOnce(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	item := pushItem("a", 1, nil)
	p.handle(context.Background(), item)
	item.Importance = 3
	p.handle(context.Background(), item)
	p.handle(context.Background(), item)
	if got := len(fake.messages()); got != 1 {
		t.Fatalf("重要度上升应只触发一次：%d", got)
	}
}

func TestNewsPushSameClusterOnlyOnce(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	first := pushItem("a", 3, nil)
	second := pushItem("b", 3, nil)
	second.ClusterID = first.ClusterID
	p.handle(context.Background(), first)
	p.handle(context.Background(), second)
	if got := len(fake.messages()); got != 1 {
		t.Fatalf("同簇应只推一次：%d", got)
	}
	if p.Stats().Deduped != 1 {
		t.Fatalf("去重计数=%d", p.Stats().Deduped)
	}
}

func TestNewsPushRestartDoesNotRepeat(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clock := time.UnixMilli(2_000_000_000_000)
	fake1 := &fakePushSend{}
	p1 := newTestNewsPusher(t, st, enabledPushConfig(), fake1, testPushChannels(), nil, func() time.Time { return clock })
	item := pushItem("a", 3, nil)
	p1.handle(context.Background(), item)
	fake2 := &fakePushSend{}
	p2 := newTestNewsPusher(t, st, enabledPushConfig(), fake2, testPushChannels(), nil, func() time.Time { return clock })
	p2.handle(context.Background(), item)
	if len(fake1.messages()) != 1 || len(fake2.messages()) != 0 {
		t.Fatalf("重启后同簇不应重复推送：%d / %d", len(fake1.messages()), len(fake2.messages()))
	}
}

func TestNewsPushRateLimitMergesSummary(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	for i := range 7 {
		p.handle(context.Background(), pushItem(string(rune('a'+i)), 3, nil))
	}
	msgs := fake.messages()
	if len(msgs) != 5 {
		t.Fatalf("10 分钟内最多即时推 5 条：%d", len(msgs))
	}
	if p.Stats().Queued != 2 {
		t.Fatalf("超出条目应进摘要队列：%d", p.Stats().Queued)
	}
	clock = clock.Add(10 * time.Minute)
	p.flushDue(context.Background())
	msgs = fake.messages()
	if len(msgs) != 6 {
		t.Fatalf("窗口结束应合并成一条摘要：%d", len(msgs))
	}
	summary := msgs[5].msg
	body := strings.Join(summary.Lines, "\n")
	if !strings.Contains(body, "另有 2 条突发新闻") || !strings.Contains(body, "突发 f") || !strings.Contains(body, "突发 g") {
		t.Fatalf("摘要内容不符：%q", body)
	}
	if p.Stats().Summarized != 2 {
		t.Fatalf("摘要条数=%d", p.Stats().Summarized)
	}
}

func TestNewsPushRateLimitPerChannel(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	channels := []store.NotifyChannel{{ID: 1, Name: "甲", Kind: "fake", Enabled: true}, {ID: 2, Name: "乙", Kind: "fake", Enabled: true}}
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, channels, nil, func() time.Time { return clock })
	for i := range 6 {
		p.handle(context.Background(), pushItem(string(rune('a'+i)), 3, nil))
	}
	counts := map[int64]int{}
	for _, m := range fake.messages() {
		counts[m.channelID]++
	}
	if counts[1] != 5 || counts[2] != 5 {
		t.Fatalf("限频应按渠道分别计算：%v", counts)
	}
	clock = clock.Add(10 * time.Minute)
	p.flushDue(context.Background())
	counts = map[int64]int{}
	for _, m := range fake.messages() {
		counts[m.channelID]++
	}
	if counts[1] != 6 || counts[2] != 6 {
		t.Fatalf("每个渠道都应收到摘要：%v", counts)
	}
}

func TestNewsPushQuietSkipsWithoutBackfill(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	cfg := enabledPushConfig()
	cfg.QuietStart = clock.In(shanghaiLocation()).Add(-time.Hour).Format("15:04")
	cfg.QuietEnd = clock.In(shanghaiLocation()).Add(time.Hour).Format("15:04")
	p := newTestNewsPusher(t, st, cfg, fake, testPushChannels(), nil, func() time.Time { return clock })
	item := pushItem("a", 3, nil)
	p.handle(context.Background(), item)
	if len(fake.messages()) != 0 || p.Stats().Muted != 1 {
		t.Fatalf("静默时段不应推送：%d 条，muted=%d", len(fake.messages()), p.Stats().Muted)
	}
	clock = clock.Add(2 * time.Hour)
	p.flushDue(context.Background())
	p.handle(context.Background(), pushItem("b", 3, nil))
	if len(fake.messages()) != 1 {
		t.Fatalf("静默期条目不应补推，只推静默期后的新条目：%d", len(fake.messages()))
	}
}

func TestNewsPushDisabledNeverSends(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	cfg := enabledPushConfig()
	cfg.Enabled = false
	p := newTestNewsPusher(t, st, cfg, fake, testPushChannels(), nil, func() time.Time { return clock })
	p.handle(context.Background(), pushItem("a", 3, nil))
	p.Submit(pushItem("b", 3, nil))
	if len(fake.messages()) != 0 || len(p.ch) != 0 {
		t.Fatalf("开关关闭时不得调用渠道或入队：%d / %d", len(fake.messages()), len(p.ch))
	}
}

func TestNewsPushSubmitDoesNotBlockWhenFull(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	for i := range cap(p.ch) {
		p.Submit(pushItem(string(rune('a'+i%26))+strconv64(int64(i)), 3, nil))
	}
	done := make(chan struct{})
	go func() { defer close(done); p.Submit(pushItem("overflow", 3, nil)) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("缓冲满时 Submit 阻塞了")
	}
	if p.Stats().Dropped != 1 {
		t.Fatalf("丢弃计数=%d", p.Stats().Dropped)
	}
}

func TestNewsPushRunLifecycle(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	p.Submit(pushItem("a", 3, nil))
	deadline := time.Now().Add(2 * time.Second)
	for len(fake.messages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(fake.messages()) != 1 {
		t.Fatal("Run 未在超时内处理推送")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run 未在取消后超时退出")
	}
}

func TestNewsPushMessageEscapesMarkdownAndRejectsUnsafeURL(t *testing.T) {
	item := pushItem("a", 3, nil)
	item.Title = "突发*[链接](https://evil.example)*_下划线_"
	item.URL = "javascript:alert(1)"
	msg := newsPushMessage(item)
	body := strings.Join(msg.Lines, "\n")
	if strings.Contains(body, "[链接](") || !strings.Contains(body, "［链接］") || strings.ContainsRune(body, '\\') {
		t.Fatalf("Markdown 未中和：%q", body)
	}
	if strings.Contains(body, "javascript:") {
		t.Fatalf("非 http/https 链接不得推送：%q", body)
	}
	item.URL = "https://example.com/ok"
	msg = newsPushMessage(item)
	if !strings.Contains(strings.Join(msg.Lines, "\n"), "https://example.com/ok") {
		t.Fatal("合法链接应保留")
	}
}

// RL1：钉钉/企微不支持反斜杠转义、Telegram 纯文本，中和后不得出现反斜杠，也不再构成链接/加粗/标题语法。
func TestSanitizeNewsMarkdownNeutralizesWithoutBackslashes(t *testing.T) {
	cases := []struct{ in, want string }{
		{"[点我](http://evil)", "［点我］（http://evil）"},
		{"**加粗**", "＊＊加粗＊＊"},
		{"# 标题", "标题"},
		{"  ## 标题", "标题"},
		{"(界面新闻)", "（界面新闻）"},
		{"A|B `code` _x_ <b> ~s~", "A｜B 'code' ＿x＿ ＜b＞ ～s～"},
		{"路径 C:\\temp", "路径 C:＼temp"},
		{"第一行\n# 第二行", "第一行\n第二行"},
	}
	for _, c := range cases {
		got := SanitizeNewsMarkdown(c.in)
		if got != c.want {
			t.Fatalf("SanitizeNewsMarkdown(%q)=%q want %q", c.in, got, c.want)
		}
		if strings.ContainsRune(got, '\\') {
			t.Fatalf("输出不得含反斜杠：%q", got)
		}
	}
}

func TestNewsPushDryRunDoesNotSendOrLog(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	cfg := enabledPushConfig()
	cfg.DryRun = true
	p := newTestNewsPusher(t, st, cfg, fake, testPushChannels(), nil, func() time.Time { return clock })
	item := pushItem("a", 3, nil)
	p.handle(context.Background(), item)
	if len(fake.messages()) != 0 {
		t.Fatal("dry-run 不得调用渠道")
	}
	if p.Stats().Pushed != 1 {
		t.Fatalf("dry-run 应统计会推送的条数：%d", p.Stats().Pushed)
	}
	if sent, _ := st.NotifySent(context.Background(), "news:"+item.ClusterID); sent {
		t.Fatal("dry-run 不得写去重记录")
	}
}

func TestNewsPushDrainFlushesPending(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	for i := range 6 {
		p.Submit(pushItem(string(rune('a'+i)), 3, nil))
	}
	p.Drain(context.Background())
	msgs := fake.messages()
	if len(msgs) != 6 {
		t.Fatalf("Drain 应处理全部缓冲并强制合并摘要：%d", len(msgs))
	}
	if !strings.Contains(strings.Join(msgs[5].msg.Lines, "\n"), "另有 1 条突发新闻") {
		t.Fatalf("摘要内容不符：%q", msgs[5].msg.Lines)
	}
}

func TestNewsPushFailedSendRetriedInSummary(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{err: "模拟失败"}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	p.handle(context.Background(), pushItem("a", 3, nil))
	if p.Stats().Pushed != 0 || p.Stats().Queued != 1 {
		t.Fatalf("失败发送应转入摘要队列：%+v", p.Stats())
	}
	fake.mu.Lock()
	fake.err = ""
	fake.mu.Unlock()
	clock = clock.Add(10 * time.Minute)
	p.flushDue(context.Background())
	msgs := fake.messages()
	if len(msgs) != 2 || !strings.Contains(strings.Join(msgs[1].msg.Lines, "\n"), "另有 1 条突发新闻") {
		t.Fatalf("窗口结束应以摘要补发失败条目：%d", len(msgs))
	}
}

func TestNewsHubFetchOnceSubmitsToPusher(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push-fetch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	item := pushItem("a", 3, nil)
	item.TS = clock.UnixMilli()
	item.FirstSeen = clock.UnixMilli()
	h := NewNewsHub(st, []ds.NewsSource{fakeNewsSource{name: "wallstreetcn", items: []ds.NewsItem{item}}})
	h.now = func() time.Time { return clock }
	h.SetPusher(p)
	if _, err := h.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.Drain(context.Background())
	if len(fake.messages()) != 1 {
		t.Fatalf("一次性抓取路径也应触发推送：%d", len(fake.messages()))
	}
}

// V11：机器人推送与网页通知共用 news.notify 的分类阈值；盘中异动快讯永不推送。
func TestNewsPushUsesSharedNotifyThresholds(t *testing.T) {
	boost := true
	notify := config.NewsNotify{Thresholds: map[string]int{"mine": 1, "macro": 2, "announcement": 2, "industry": 3, "overseas": 3, "crypto": 0, "market": 3}, MineBoost: &boost, PerMinute: 3}
	cases := []struct {
		name       string
		source     string
		category   string
		importance int
		mine       bool
		want       int
	}{
		{"宏观重要", "cls_telegraph", "macro", 2, false, 1},
		{"行业重要不推", "cls_telegraph", "industry", 2, false, 0},
		{"行业重要但与我相关降一级", "cls_telegraph", "industry", 2, true, 1},
		{"与我相关的一般级别", "eastmoney_notice", "announcement", 1, true, 1},
		{"加密紧急也不推", "coindesk_rss", "crypto", 3, false, 0},
		{"盘中异动与我相关也不推", "tdx_unusual", "market", 1, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			fake := &fakePushSend{}
			clock := time.UnixMilli(2_000_000_000_000)
			var interest map[string]struct{}
			codes := []string{"600519"}
			if tc.mine {
				interest = map[string]struct{}{"600519": {}}
			}
			p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), interest, func() time.Time { return clock })
			p.SetNotify(func() config.NewsNotify { return notify })
			item := pushItem("a", tc.importance, codes)
			item.Source, item.Category = tc.source, tc.category
			p.handle(context.Background(), item)
			if got := len(fake.messages()); got != tc.want {
				t.Fatalf("发送条数=%d，期望 %d", got, tc.want)
			}
		})
	}
}

// 配置里还没有 news.notify（未经 Normalize 推导）时，机器人推送沿用 news.push 的旧阈值，不会突然换成默认矩阵。
func TestNewsPushFallsBackToPushThresholdsWithoutNotify(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "push.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakePushSend{}
	clock := time.UnixMilli(2_000_000_000_000)
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), nil, func() time.Time { return clock })
	p.SetNotify(func() config.NewsNotify { return config.NewsNotify{} })
	item := pushItem("macro", 2, nil)
	item.Category = "macro" // 默认矩阵下宏观 ≥重要会推；旧口径全局阈值是 3，不推
	p.handle(context.Background(), item)
	if got := len(fake.messages()); got != 0 {
		t.Fatalf("缺 news.notify 时应沿用旧阈值（3），实际推送 %d 条", got)
	}
}
