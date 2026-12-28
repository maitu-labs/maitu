package job

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type fakeEvents struct {
	mu    sync.Mutex
	calls []events.Kind
	block chan struct{}
	fail  map[events.Kind]error
	data  map[events.Kind][]events.Event
}

func (f *fakeEvents) Fetch(ctx context.Context, kind events.Kind, q events.Query) ([]events.Event, error) {
	f.mu.Lock()
	f.calls = append(f.calls, kind)
	block := f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	if q.From == "" || q.Limit <= 0 {
		return nil, errors.New("window missing")
	}
	if err := f.fail[kind]; err != nil {
		return nil, err
	}
	return f.data[kind], nil
}

func TestEventCalendarChecksTrackCoverage(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "checks.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	fake := &fakeEvents{}
	e := NewEventSyncer(st, fake)
	e.now = func() time.Time { return now }
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{"600519": store.SecStock}
	if c := CheckCNEvents(ctx, st, codes); c.Verified || c.CheckedAt != "" {
		t.Fatalf("未同步：%+v", c)
	}
	if _, err := e.Sync(ctx, EventScopeWatch, nil); err != nil {
		t.Fatal(err)
	}
	if c := CheckCNEvents(ctx, st, codes); !c.Verified || c.CheckedAt != now.Format(time.RFC3339) {
		t.Fatalf("成功但零新增仍要记录：%+v", c)
	}
	codes["000001"] = store.SecStock
	if c := CheckCNEvents(ctx, st, codes); c.Verified {
		t.Fatalf("新增自选未经核实：%+v", c)
	}
	now = now.Add(time.Hour)
	fake.fail = map[events.Kind]error{events.KindLockup: errors.New("缺解禁数据")}
	if _, err := e.Sync(ctx, EventScopeMarket, nil); err != nil {
		t.Fatal(err)
	}
	if c := CheckCNEvents(ctx, st, codes); c.Verified || c.CheckedAt != now.Format(time.RFC3339) {
		t.Fatalf("部分失败仍未核实：%+v", c)
	}
	now = now.Add(time.Hour)
	fake.fail = nil
	if _, err := e.Sync(ctx, EventScopeMarket, nil); err != nil {
		t.Fatal(err)
	}
	if c := CheckCNEvents(ctx, st, codes); !c.Verified {
		t.Fatalf("成功查全市场后覆盖新自选：%+v", c)
	}
}

func TestEventCalendarUSChecksRequireEntireList(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	put := func(sym, status string) {
		if err := st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlDatasetEvents, status, "", "", now); err != nil {
			t.Fatal(err)
		}
	}
	codes := []string{"AAPL", "QQQ"}
	put("AAPL", store.IntlFetchOK)
	if c := CheckUSEvents(ctx, st, codes); c.Verified {
		t.Fatal("还有未查的证券")
	}
	put("QQQ", store.IntlFetchNone)
	if c := CheckUSEvents(ctx, st, codes); !c.Verified || c.CheckedAt == "" {
		t.Fatalf("明确查无财报应算已核实：%+v", c)
	}
	put("AAPL", store.IntlFetchFailed)
	if c := CheckUSEvents(ctx, st, codes); c.Verified {
		t.Fatal("上次成功不代表本次成功")
	}
}

func TestEventSyncerP10(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "events.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	fake := &fakeEvents{
		fail: map[events.Kind]error{events.KindSurvey: errors.New("http 403")},
		data: map[events.Kind][]events.Event{
			events.KindForecast: {{Kind: events.KindForecast, Code: "600519", Name: "贵州茅台", Date: "2026-12-02", Title: "业绩预告（2026年报）：预增"}, {Kind: events.KindForecast, Code: "000002", Date: "2026-12-02", Title: "业绩预告（2026年报）：预亏"}},
			events.KindLockup:   {{Kind: events.KindLockup, Code: "600519", Name: "贵州茅台", Date: "2027-01-05", Title: "限售解禁：首发原股东限售股份"}},
			events.KindHolder:   {{Kind: events.KindHolder, Code: "510300", Date: "2026-12-01", Title: "股东减持：某基金"}},
		},
	}
	syncer := NewEventSyncer(st, fake)
	syncer.now = func() time.Time { return now }

	// 自选为空：不发请求
	rep, err := syncer.Sync(ctx, "", nil)
	if err != nil || rep.Message == "" || len(fake.calls) != 0 {
		t.Fatalf("empty watch rep=%+v err=%v calls=%v", rep, err, fake.calls)
	}
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	// 用户 CSV 导入的同名事件必须保留
	csv := store.CorporateEvent{Kind: store.SecStock, Code: "600519", Type: "lockup", Date: "2027-01-05", Title: "贵州茅台 限售解禁：首发原股东限售股份", Source: "csv"}
	if err := st.ImportCorporateEvents(ctx, []store.CorporateEvent{csv}, now); err != nil {
		t.Fatal(err)
	}
	rep, err = syncer.Sync(ctx, EventScopeWatch, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Codes != 1 || len(rep.Kinds) != len(events.AllKinds) || rep.Inserted != 1 {
		t.Fatalf("rep=%+v", rep)
	}
	for _, k := range rep.Kinds {
		if k.Kind == events.KindSurvey && k.Error == "" {
			t.Fatal("失败子源应记录错误")
		}
		if k.Kind == events.KindForecast && (k.Fetched != 2 || k.Kept != 1 || k.Inserted != 1) {
			t.Fatalf("forecast=%+v", k)
		}
		if k.Kind == events.KindLockup && (k.Kept != 1 || k.Inserted != 0) {
			t.Fatalf("lockup 应命中 CSV 已有行不覆盖: %+v", k)
		}
	}
	items, err := st.CorporateEvents(ctx, map[string]string{"stock:600519": store.SecStock}, "2026-11-01", "2027-02-01")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, it := range items {
		sources[it.Type] = it.Source
	}
	if sources["lockup"] != "csv" || sources["earnings_forecast"] != EventSource {
		t.Fatalf("sources=%v", sources)
	}
	// 冷却
	if _, err := syncer.Sync(ctx, EventScopeWatch, nil); !errors.Is(err, ErrEventSyncCooldown) {
		t.Fatalf("want cooldown, got %v", err)
	}
	now = now.Add(4 * time.Minute)
	// 全市场：基金代码按 fund 落库；幂等
	rep, err = syncer.Sync(ctx, EventScopeMarket, []events.Kind{events.KindForecast, events.KindHolder})
	if err != nil || rep.Inserted != 2 {
		t.Fatalf("market rep=%+v err=%v", rep, err)
	}
	fund, _ := st.CorporateEvents(ctx, map[string]string{"fund:510300": store.SecFund}, "2026-11-01", "2027-02-01")
	if len(fund) != 1 || fund[0].Kind != store.SecFund {
		t.Fatalf("fund=%+v", fund)
	}
	// 全部失败返回错误
	now = now.Add(4 * time.Minute)
	if _, err := syncer.Sync(ctx, EventScopeMarket, []events.Kind{events.KindSurvey}); err == nil {
		t.Fatal("全部失败应报错")
	}
	if _, err := syncer.Sync(ctx, "bad", nil); err == nil {
		t.Fatal("非法 scope 应报错")
	}
}

func TestEventSyncerBusy(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "events-busy.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakeEvents{block: make(chan struct{})}
	syncer := NewEventSyncer(st, fake)
	done := make(chan struct{})
	go func() {
		_, _ = syncer.Sync(context.Background(), EventScopeMarket, []events.Kind{events.KindForecast})
		close(done)
	}()
	for {
		fake.mu.Lock()
		n := len(fake.calls)
		fake.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := syncer.Sync(context.Background(), EventScopeMarket, nil); !errors.Is(err, ErrEventSyncBusy) {
		t.Fatalf("want busy, got %v", err)
	}
	close(fake.block)
	<-done
}

func TestLockupRefresh(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "lock.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	if err := st.WatchStock(ctx, "stock", "301295", now); err != nil {
		t.Fatal(err)
	}
	old := store.CorporateEvent{Kind: "stock", Code: "301295", Type: "lockup", Date: "2026-12-28", Source: EventSource, Title: "美硕科技 限售解禁：首发，实际可流通 7140 万股（约 17.86 亿元）"}
	csv, other, unwatched, history := old, old, old, old
	csv.Source, csv.Title = "csv", "手工"
	other.Type = "holder_trade"
	unwatched.Code = "603004"
	history.Date = "2026-10-01"
	oldPrice := old
	oldPrice.Title = "美硕科技 限售解禁：首发，实际可流通 7140 万股（约 18 亿元）"
	if err := st.ImportCorporateEvents(ctx, []store.CorporateEvent{old, oldPrice, csv, other, unwatched, history}, now); err != nil {
		t.Fatal(err)
	}
	fake := &fakeEvents{data: map[events.Kind][]events.Event{}}
	s := NewEventSyncer(st, fake)
	s.now = func() time.Time { return now }
	syncOnce := func() (int, error) {
		now = now.Add(time.Hour)
		rep, err := s.Sync(ctx, EventScopeWatch, []events.Kind{events.KindLockup})
		return rep.Inserted, err
	}
	read := func(want int) []store.CorporateEvent {
		t.Helper()
		items, err := st.CorporateEvents(ctx, nil, "2026-09-01", "2027-01-01")
		if err != nil || len(items) != want {
			t.Fatalf("got %+v %v, want %d", items, err, want)
		}
		for _, it := range items {
			if it.Source == EventSource && it.Type == "lockup" && it.Title == old.Title {
				t.Fatal("旧版错误流通数仍对外可见")
			}
		}
		return items
	}
	read(5)
	fake.fail = map[events.Kind]error{events.KindLockup: errors.New("半页")}
	if _, err := syncOnce(); err == nil {
		t.Fatal("不应接受半页")
	}
	fake.fail = nil
	fake.data[events.KindLockup] = make([]events.Event, 2000)
	if _, err := syncOnce(); err == nil {
		t.Fatal("触顶不应替换")
	}
	read(5)
	a := events.Event{Kind: events.KindLockup, Code: "301295", Date: old.Date, Title: "限售解禁：预计新增流通 1784.9998 万股（首发）"}
	b := a
	b.Title = "限售解禁：预计新增流通 20 万股（定增）"
	fake.data[events.KindLockup] = []events.Event{a, b}
	for _, want := range []int{2, 0} {
		if n, err := syncOnce(); err != nil || n != want {
			t.Fatalf("inserted=%d err=%v", n, err)
		}
		read(6)
	}
	a.Title = "限售解禁：预计新增流通 1,785 万股（首发）"
	fake.data[events.KindLockup] = []events.Event{a, b}
	if n, err := syncOnce(); err != nil || n != 1 {
		t.Fatalf("修订 %d %v", n, err)
	}
	read(6)
	a.Date = "2026-12-30"
	fake.data[events.KindLockup] = []events.Event{a}
	if n, err := syncOnce(); err != nil || n != 1 {
		t.Fatalf("改日 %d %v", n, err)
	}
	var kept int
	for _, it := range read(5) {
		if it.Source == "csv" || it.Type == other.Type || it.Code == unwatched.Code || it.Date == history.Date || it.Date == a.Date {
			kept++
		}
	}
	if kept != 5 {
		t.Fatal("跨范围误删或旧值残留")
	}
}
