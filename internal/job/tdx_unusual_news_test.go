package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestTDXUnusualNewsOffSessionNoRequest(t *testing.T) {
	f := &fakeMonitor{unusual: map[uint8][]tdx.Unusual{tdx.MarketSZ: {{Code: "000001", Time: "10:00:00", Desc: "封涨停板", Type: 20}}}}
	now := time.Unix(1700000000, 0)
	m := newTestMonitor(t, f, false, &now) // 非交易时段
	src := NewTDXUnusualNewsSource(nil, m)
	src.now = func() time.Time { return now }
	items, _, err := src.Fetch(context.Background(), "")
	if err != nil || len(items) != 0 {
		t.Fatalf("非交易时段应空且不请求：%v err=%v", items, err)
	}
	if _, unusual, _ := f.counts(); unusual != 0 {
		t.Fatalf("非交易时段不应发请求：unusualCalls=%d", unusual)
	}
}

func TestTDXUnusualNewsFetchStableIDDedup(t *testing.T) {
	f := &fakeMonitor{unusual: map[uint8][]tdx.Unusual{
		tdx.MarketSZ: {
			{Code: "000001", Time: "10:00:00", Desc: "封涨停板", Type: 20},
			{Code: "000001", Time: "10:00:30", Desc: "封涨停板", Type: 20}, // 同股同类型同分钟 → 去重
			{Code: "000001", Time: "10:01:00", Desc: "封涨停板", Type: 20}, // 不同分钟
		},
	}}
	now := time.Unix(1700000000, 0)
	m := newTestMonitor(t, f, true, &now)
	m.unusualStep(context.Background()) // 后台采集器先采一轮
	src := NewTDXUnusualNewsSource(nil, m)
	src.now = func() time.Time { return now }
	items, _, err := src.Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("同股同类型同分钟去重后应 2 条：%d", len(items))
	}
	// 监控按时间倒序：10:01 在前，10:00（由 10:00:30 与 10:00:00 去重）在后。
	if items[0].ID != "tdx_unusual:000001:20:10:01" || items[1].ID != "tdx_unusual:000001:20:10:00" {
		t.Fatalf("ID 格式/去重错误：%s %s", items[0].ID, items[1].ID)
	}
	if items[0].Importance != 1 || items[0].Source != "tdx_unusual" || items[0].Market != "cn" {
		t.Fatalf("条目元数据错误：%+v", items[0])
	}
	// ID 稳定：再次抓取（读同一缓冲）得到相同 ID。
	items2, _, _ := src.Fetch(context.Background(), "")
	if len(items2) != 2 || items2[0].ID != items[0].ID {
		t.Fatalf("ID 应稳定可重复：%+v", items2)
	}
}

func TestTDXUnusualNewsDefaultDisabled(t *testing.T) {
	for _, name := range config.Default().News.Sources {
		if name == "tdx_unusual" {
			t.Fatal("默认配置不应启用 tdx_unusual")
		}
	}
}

func TestTDXUnusualNewsInterval(t *testing.T) {
	if sourceInterval("tdx_unusual") != 60*time.Second {
		t.Fatal("tdx_unusual 采集间隔应 60 秒")
	}
}

func TestTDXUnusualNewsNoPushEvenWatched(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "unusual-news.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.WatchStock(ctx, store.SecStock, "600519", time.Now()); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	clock := time.Unix(1700000000, 0)
	h.now = func() time.Time { return clock }
	// 标题含个股关键词「减持」且关联自选，正常会计分抬到 3；异动应固定 1。
	item := ds.NewsItem{
		ID: "tdx_unusual:600519:20:10:00", Source: "tdx_unusual",
		TS: clock.UnixMilli(), Title: "贵州茅台 10:00 减持", Codes: []string{"600519"},
		Importance: 1, Market: "cn",
	}
	prepared := h.prepare(ctx, []ds.NewsItem{item})
	if len(prepared) != 1 || prepared[0].Importance != 1 {
		t.Fatalf("异动 importance 应固定 1（不计分加成）：%+v", prepared)
	}
	if prepared[0].ClusterID != item.ID {
		t.Fatalf("异动应独立成簇（ID）：%s", prepared[0].ClusterID)
	}
	fake := &fakePushSend{}
	p := newTestNewsPusher(t, st, enabledPushConfig(), fake, testPushChannels(), map[string]struct{}{"600519": {}}, func() time.Time { return clock })
	p.handle(ctx, prepared[0])
	if got := len(fake.messages()); got != 0 {
		t.Fatalf("异动不应触发推送：%d", got)
	}
}

// RV1：新闻源与 REST 共用 monitor 过滤，板块/指数代码不进入快讯流。
func TestTDXUnusualNewsFiltersBoardCodes(t *testing.T) {
	f := &fakeMonitor{unusual: map[uint8][]tdx.Unusual{tdx.MarketSZ: {
		{Code: "880099", Time: "10:00:00", Desc: "板块异动", Type: 20},
		{Code: "000001", Time: "10:01:00", Desc: "封涨停板", Type: 20},
		{Code: "399001", Time: "10:02:00", Desc: "指数异动", Type: 20},
	}}}
	now := time.Unix(1700000000, 0)
	m := newTestMonitor(t, f, true, &now)
	m.unusualStep(context.Background()) // 后台采集器先采一轮
	src := NewTDXUnusualNewsSource(nil, m)
	src.now = func() time.Time { return now }
	items, _, err := src.Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Codes[0] != "000001" || items[0].ID != "tdx_unusual:000001:20:10:01" {
		t.Fatalf("板块/指数条目应被过滤，只留个股：%+v", items)
	}
}

// V2：采集器还在定位今日列表（warming）时，新闻源返回空且不报错。
func TestTDXUnusualNewsWarmingNoError(t *testing.T) {
	f := &fakeMonitor{unusual: map[uint8][]tdx.Unusual{tdx.MarketSZ: {{Code: "000001", Time: "10:00:00", Desc: "封涨停板", Type: 20}}}}
	now := time.Unix(1700000000, 0)
	m := newTestMonitor(t, f, true, &now)
	src := NewTDXUnusualNewsSource(nil, m)
	src.now = func() time.Time { return now }
	items, _, err := src.Fetch(context.Background(), "")
	if err != nil || len(items) != 0 {
		t.Fatalf("warming 时应返回空且不报错：%v err=%v", items, err)
	}
}
