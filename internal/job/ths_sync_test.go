package job

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeDatasetSource 是测试用的 dataset_source：按数据集返回固定的行或错误（行已是宿主清洗后的类型）。
type fakeDatasetSource struct {
	mu       sync.Mutex
	name     string
	infos    []ds.DatasetInfo
	listErr  error
	rows     map[string][]ds.DatasetRow
	errs     map[string]error
	requests []ds.DatasetRequest
}

func (f *fakeDatasetSource) Name() string { return f.name }

func (f *fakeDatasetSource) Datasets(context.Context) ([]ds.DatasetInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.infos, f.listErr
}

func (f *fakeDatasetSource) Fetch(_ context.Context, req ds.DatasetRequest) (ds.DatasetPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if err := f.errs[req.Dataset]; err != nil {
		return ds.DatasetPage{}, err
	}
	rows := f.rows[req.Dataset]
	if req.Dataset == DatasetBoardMembs {
		var kept []ds.DatasetRow
		for _, r := range rows {
			if r["boardId"] == req.Params["boardId"] {
				kept = append(kept, r)
			}
		}
		rows = kept
	}
	// 第一页给一半，带游标，第二页给剩下的（覆盖翻页）。
	if len(rows) > 1 && req.Cursor == "" {
		return ds.DatasetPage{Rows: rows[:1], NextCursor: "p2", AsOf: 1000}, nil
	}
	if req.Cursor == "p2" {
		return ds.DatasetPage{Rows: rows[1:], AsOf: 2000}, nil
	}
	return ds.DatasetPage{Rows: rows, AsOf: 1000}, nil
}

func (f *fakeDatasetSource) set(fn func(f *fakeDatasetSource)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

const thsTestDay = "2026-12-16" // 周三

func newFakeTHS() *fakeDatasetSource {
	all := []string{DatasetLimitUp, DatasetLimitDown, DatasetLimitBreak, DatasetLadder, DatasetStats, DatasetAnomaly, DatasetBoardList, DatasetBoardMembs}
	f := &fakeDatasetSource{name: "ths-finance", errs: map[string]error{}}
	for _, id := range all {
		f.infos = append(f.infos, ds.DatasetInfo{ID: id, History: ds.DatasetHistoryDate})
	}
	f.rows = map[string][]ds.DatasetRow{
		DatasetLimitUp: {
			{"date": thsTestDay, "code": "600001", "name": "甲", "reason": "机器人", "firstTime": "09:31", "sealAmount": 1.2e8, "boardText": "3天2板", "boardCount": int64(2),
				"maxSealAmount": 3e8, "isSt": false, "isNew": true},
			{"date": thsTestDay, "code": "600002", "name": "乙"},
			{"date": "2026-12-15", "code": "600003"}, // 日期不符，丢弃
		},
		DatasetLimitDown:  {{"date": thsTestDay, "code": "600004", "name": "丁"}},
		DatasetLimitBreak: {{"date": thsTestDay, "code": "600005", "openCount": int64(3)}},
		DatasetLadder:     {{"date": thsTestDay, "code": "600001", "boardCount": int64(2), "sealNextDay": true}},
		DatasetStats:      {{"date": thsTestDay, "limitUp": int64(2), "maxBoard": int64(2), "touchedLimitUp": int64(3), "promotion2": 0.4}},
		DatasetAnomaly:    {{"date": thsTestDay, "code": "600006", "time": "10:01", "tag": "拉升", "reason": "订单超预期", "keywords": "订单、业绩", "sourceId": "s1"}},
		DatasetBoardList:  {{"boardId": "886042.TI", "name": "机器人", "category": "concept"}},
		DatasetBoardMembs: {{"boardId": "886042.TI", "code": "600001", "name": "甲"}, {"boardId": "886042.TI", "code": "600002"}},
	}
	return f
}

type thsHarness struct {
	t     *testing.T
	st    *store.Store
	d     *DatasetSync
	src   *fakeDatasetSource
	names []string
	now   time.Time
	open  bool
	syncs int
}

func newTHSHarness(t *testing.T) *thsHarness {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "ths.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &thsHarness{t: t, st: st, src: newFakeTHS(), names: []string{"ths-finance"}, now: time.Date(2026, 12, 16, 10, 0, 0, 0, ds.Shanghai), open: true}
	d := NewDatasetSync(st)
	d.now = func() time.Time { return h.now }
	d.logf = func(string, ...any) {}
	d.sources = func() []string { return h.names }
	d.build = func(name string) (ds.DatasetSource, error) {
		if name != h.src.name {
			return nil, fmt.Errorf("unknown %s", name)
		}
		return h.src, nil
	}
	d.session = func(context.Context, time.Time) bool { return h.open }
	d.trading = func(context.Context, string) (bool, error) { return true, nil }
	d.gap = 0
	d.SetOnSync(func() { h.syncs++ })
	h.d = d
	return h
}

func TestDatasetSyncRoundStoresAndGates(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	for _, id := range []string{DatasetLimitUp, DatasetAnomaly} {
		if _, ok := h.d.DatasetAvailable(id); ok {
			t.Fatalf("同步前一律隐藏：%s", id)
		}
	}
	if !h.d.Pending(DatasetLimitUp) {
		t.Fatal("有插件、还没同步过时 pending")
	}
	h.d.Round(ctx)
	if h.d.Pending(DatasetLimitUp) {
		t.Fatal("同步过就不再 pending")
	}
	if h.syncs != 1 {
		t.Fatalf("写入新数据后回调一次：%d", h.syncs)
	}
	pool, err := h.st.LimitPool(ctx, thsTestDay)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, r := range pool {
		kinds[r.Kind]++
	}
	if kinds[store.LimitKindUp] != 2 || kinds[store.LimitKindDown] != 1 || kinds[store.LimitKindBreak] != 1 || kinds[store.LimitKindLadder] != 1 {
		t.Fatalf("各池行数（翻页取全、丢弃错日期）：%v", kinds)
	}
	for _, r := range pool {
		if r.Code == "600002" && (r.SealAmount != nil || r.BoardCount != nil || r.MaxSealAmount != nil || r.IsNew != nil) {
			t.Fatalf("缺失字段不补 0：%+v", r)
		}
		if r.Code == "600001" && r.Kind == store.LimitKindUp && (r.MaxSealAmount == nil || *r.MaxSealAmount != 3e8 || r.IsNew == nil || !*r.IsNew || r.IsST == nil || *r.IsST) {
			t.Fatalf("可选字段入库：%+v", r)
		}
		if r.Kind == store.LimitKindLadder && (r.SealNextDay == nil || !*r.SealNextDay) {
			t.Fatalf("连板天梯 sealNextDay：%+v", r)
		}
	}
	if s, ok, _ := h.st.LimitStatsOn(ctx, thsTestDay); !ok || s.MaxBoard == nil || *s.MaxBoard != 2 || s.Source != "ths-finance" ||
		s.TouchedLimitUp == nil || *s.TouchedLimitUp != 3 || s.Promotion2 == nil || *s.Promotion2 != 0.4 || s.Promotion3 != nil {
		t.Fatalf("涨停统计：%+v", s)
	}
	if a, _ := h.st.AnomaliesOn(ctx, thsTestDay, nil); len(a) != 1 || a[0].Reason != "订单超预期" || a[0].Keywords != "订单、业绩" || a[0].SourceID != "s1" {
		t.Fatalf("当日异动原因：%+v", a)
	}
	st, ok := h.d.DatasetAvailable(DatasetLimitUp)
	if !ok || st.Date != thsTestDay || st.Rows != 2 || st.AsOf != 2000 || st.Final {
		t.Fatalf("盘中同步状态：%+v %v", st, ok)
	}
	// 插件被卸载：库里的行还在，但不再显示。
	h.names = nil
	if _, ok := h.d.DatasetAvailable(DatasetLimitUp); ok {
		t.Fatal("提供方不再挂载时隐藏")
	}
}

func TestDatasetSyncNotConfiguredHidesAll(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	nc := fmt.Errorf("填写 Key 后启用：%w", ext.ErrNotConfigured)
	h.src.set(func(f *fakeDatasetSource) {
		for id := range f.rows {
			f.errs[id] = nc
		}
	})
	h.d.Round(ctx)
	if n := len(h.src.requests); n != 1 {
		t.Fatalf("未配置时第一次拉取就停下：%d 次", n)
	}
	for _, id := range []string{DatasetLimitUp, DatasetLimitDown, DatasetStats, DatasetAnomaly} {
		if _, ok := h.d.DatasetAvailable(id); ok {
			t.Fatalf("未配置时隐藏：%s", id)
		}
	}
	if pool, _ := h.st.LimitPool(ctx, thsTestDay); len(pool) != 0 {
		t.Fatalf("未配置不写库：%+v", pool)
	}
	if h.syncs != 0 {
		t.Fatal("没有新数据不回调")
	}
	// 未配置两分钟后复查；填好 Key 后下一轮就能取到。
	h.now = h.now.Add(dsConfigEvery)
	if !h.d.dueRound(ctx, h.now) {
		t.Fatal("未配置两分钟后复查")
	}
	h.src.set(func(f *fakeDatasetSource) { f.errs = map[string]error{} })
	h.d.Round(ctx)
	if _, ok := h.d.DatasetAvailable(DatasetLimitUp); !ok {
		t.Fatal("填好 Key 后可用")
	}
}

func TestDatasetSyncUnauthorizedIsPerDataset(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.src.set(func(f *fakeDatasetSource) {
		f.errs[DatasetLimitDown] = fmt.Errorf("未获授权：跌停池：%w", ext.ErrUnauthorized)
		f.errs[DatasetAnomaly] = ds.ErrNotSupported
	})
	h.d.Round(ctx)
	if _, ok := h.d.DatasetAvailable(DatasetLimitDown); ok {
		t.Fatal("未授权的数据集隐藏")
	}
	if _, ok := h.d.DatasetAvailable(DatasetAnomaly); ok {
		t.Fatal("不支持的数据集隐藏")
	}
	if _, ok := h.d.DatasetAvailable(DatasetLimitUp); !ok {
		t.Fatal("其他数据集照常")
	}
	snap := h.d.Snapshot()
	if snap.Datasets[DatasetLimitDown].Status != DatasetUnauthorized || snap.Datasets[DatasetAnomaly].Status != DatasetUnsupported {
		t.Fatalf("状态：%+v", snap.Datasets)
	}
}

func TestDatasetSyncRateLimitKeepsLastGood(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.d.Round(ctx)
	h.src.set(func(f *fakeDatasetSource) { f.errs[DatasetLimitUp] = fmt.Errorf("限流：%w", ext.ErrRateLimited) })
	before := len(h.src.requests)
	h.now = h.now.Add(dsSessionEvery)
	h.d.Round(ctx)
	if n := len(h.src.requests) - before; n != 1 {
		t.Fatalf("限流时这一轮停下：%d 次", n)
	}
	st, ok := h.d.DatasetAvailable(DatasetLimitUp)
	if !ok || st.Date != thsTestDay || st.Error == "" {
		t.Fatalf("限流时保留上次结果并记下错误：%+v %v", st, ok)
	}
	// 盘中：上游临时失败后照常 5 分钟一轮（T3 实测上游 504 几分钟就恢复，不能让首页卡停 30 分钟）。
	if h.d.dueRound(ctx, h.now.Add(time.Minute)) || !h.d.dueRound(ctx, h.now.Add(dsSessionEvery)) {
		t.Fatal("盘中失败后 5 分钟再试")
	}
	// 盘外：失败后按重试间隔（30 分钟）再试。
	h.open = false
	if h.d.dueRound(ctx, h.now.Add(dsOffEvery)) || !h.d.dueRound(ctx, h.now.Add(dsRetryEvery)) {
		t.Fatal("盘外失败后按重试间隔（30 分钟）再试")
	}
}

// 涨停池本身未授权时盘中也不按 5 分钟重试，按 30 分钟（宿主另有 24 小时的未授权记忆，不打上游）。
func TestDatasetSyncUnauthorizedLimitUpRetriesSlowly(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.src.set(func(f *fakeDatasetSource) {
		f.errs[DatasetLimitUp] = fmt.Errorf("未获授权：涨停池：%w", ext.ErrUnauthorized)
	})
	h.d.Round(ctx)
	if h.d.dueRound(ctx, h.now.Add(dsSessionEvery)) || !h.d.dueRound(ctx, h.now.Add(dsRetryEvery)) {
		t.Fatal("涨停池未授权：30 分钟后再试")
	}
}

func TestDatasetSyncScheduleAndDisplayDay(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	if !h.d.dueRound(ctx, h.now) {
		t.Fatal("从没同步过时马上同步")
	}
	h.d.Round(ctx)
	if h.d.dueRound(ctx, h.now.Add(dsSessionEvery-time.Second)) || !h.d.dueRound(ctx, h.now.Add(dsSessionEvery)) {
		t.Fatal("盘中每 5 分钟一轮")
	}
	// 收盘后：取到定稿后不再取。
	h.open = false
	h.now = time.Date(2026, 12, 16, 15, 10, 0, 0, ds.Shanghai)
	if !h.d.dueRound(ctx, h.now) {
		t.Fatal("收盘后取一次定稿")
	}
	h.d.Round(ctx)
	if st, _ := h.d.DatasetAvailable(DatasetLimitUp); !st.Final {
		t.Fatalf("15:05 之后的是定稿：%+v", st)
	}
	if h.d.dueRound(ctx, h.now.Add(3*time.Hour)) {
		t.Fatal("定稿后不再取")
	}
	// 盘前：显示上一个交易日；全市场异动原因只有当天，不取。
	h.now = time.Date(2026, 12, 17, 9, 0, 0, 0, ds.Shanghai)
	if got := h.d.DisplayDay(ctx); got != thsTestDay {
		t.Fatalf("盘前显示上一个交易日：%s", got)
	}
	h.src.set(func(f *fakeDatasetSource) { f.requests = nil })
	h.d.Round(ctx)
	if st, ok := h.d.DatasetAvailable(DatasetAnomaly); !ok || st.Date != thsTestDay {
		t.Fatalf("盘前保留上次的当日异动原因状态：%+v %v", st, ok)
	}
	for _, req := range h.src.requests {
		if req.Dataset == DatasetAnomaly {
			t.Fatalf("显示日不是今天时不取全市场异动原因：%+v", req)
		}
		if req.Date != thsTestDay && req.Dataset != DatasetBoardList {
			t.Fatalf("按显示日取：%+v", req)
		}
	}
}

func TestDatasetSyncBoards(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.open = false
	if !h.d.dueBoards(ctx, h.now) {
		t.Fatal("盘外且从没同步过板块")
	}
	h.d.syncBoards(ctx)
	boards, err := h.st.ThsBoards(ctx, "concept")
	if err != nil || len(boards) != 1 || boards[0].ID != "886042.TI" || boards[0].Members != 2 {
		t.Fatalf("板块与成分：%v %+v", err, boards)
	}
	if h.d.dueBoards(ctx, h.now.Add(time.Hour)) {
		t.Fatal("24 小时内不重复")
	}
	if st, ok := h.d.DatasetAvailable(DatasetBoardMembs); !ok || st.Rows != 1 {
		t.Fatalf("成分同步状态：%+v", st)
	}
	var cats []string
	for _, req := range h.src.requests {
		if req.Dataset == DatasetBoardList {
			cats = append(cats, req.Params["category"])
		}
	}
	if len(cats) < 2 || cats[0] != "concept" {
		t.Fatalf("按类别取板块列表：%v", cats)
	}
}

func TestDatasetSyncStockHistory(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.d.Round(ctx)
	h.src.set(func(f *fakeDatasetSource) {
		f.rows[DatasetAnomaly] = []ds.DatasetRow{
			{"date": "2026-12-10", "code": "600009", "reason": "旧原因"},
			{"date": "2026-12-11", "code": "600010", "reason": "别的股票，丢弃"},
		}
		f.requests = nil
	})
	if !h.d.fetchStockHistory(ctx, "600009") {
		t.Fatal("个股区间拉取成功")
	}
	req := h.src.requests[0]
	if req.Params["code"] != "600009" || req.From != "2026-11-16" || req.To != thsTestDay || req.Date != "" {
		t.Fatalf("个股区间请求：%+v", req)
	}
	got, _ := h.st.AnomaliesForStock(ctx, "600009", "2026-12-01", 10)
	if len(got) != 1 {
		t.Fatalf("只存这只股票：%+v", got)
	}
	if other, _ := h.st.AnomaliesForStock(ctx, "600010", "2026-12-01", 10); len(other) != 0 {
		t.Fatalf("别的股票不存：%+v", other)
	}
}

// 打开看盘页时后台补取：刚开始或还在进行时返回 true（看盘页过几秒再取一次），补取完成后 6 小时内返回 false。
func TestDatasetSyncRequestStockHistoryPending(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	if h.d.RequestStockHistory("600009") {
		t.Fatal("还没同步过（异动原因不可用）时不补取")
	}
	h.d.Round(ctx)
	h.src.set(func(f *fakeDatasetSource) {
		f.rows[DatasetAnomaly] = []ds.DatasetRow{{"date": "2026-12-10", "code": "600009", "reason": "旧原因"}}
	})
	if !h.d.RequestStockHistory("600009") {
		t.Fatal("开始补取：pending")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.d.mu.Lock()
		_, done := h.d.stockMemo["600009"]
		h.d.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("后台补取没有完成")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.d.RequestStockHistory("600009") {
		t.Fatal("补取完成后 6 小时内不再补取，也不再 pending")
	}
	if got, _ := h.st.AnomaliesForStock(ctx, "600009", "2026-12-01", 10); len(got) != 1 {
		t.Fatalf("补取的结果进库：%+v", got)
	}
}

// 补取失败后 2 分钟内不再发起（看盘页按 pending 轮询，不能每次都打上游），过了再试。
func TestDatasetSyncStockHistoryFailureBacksOff(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.d.Round(ctx)
	h.src.set(func(f *fakeDatasetSource) {
		f.errs[DatasetAnomaly] = fmt.Errorf("上游 504：%w", ext.ErrUpstreamDown)
		f.requests = nil
	})
	if !h.d.RequestStockHistory("600011") {
		t.Fatal("第一次：开始补取")
	}
	waitStock := func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			h.d.mu.Lock()
			busy := h.d.stockFlight["600011"]
			h.d.mu.Unlock()
			if !busy {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("补取没有结束")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitStock()
	n := len(h.src.requests)
	if h.d.RequestStockHistory("600011") || len(h.src.requests) != n {
		t.Fatal("失败后 2 分钟内不再发起，也不再 pending")
	}
	h.now = h.now.Add(dsStockFailTTL)
	h.src.set(func(f *fakeDatasetSource) { delete(f.errs, DatasetAnomaly) })
	if !h.d.RequestStockHistory("600011") {
		t.Fatal("过了 2 分钟再试")
	}
	waitStock()
}

// 不启用定时任务时懒启动：Wake 之前 Step 什么也不做。
func TestDatasetSyncLazyUntilWake(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.d.SetLazy(true)
	h.d.Step(ctx)
	if len(h.src.requests) != 0 {
		t.Fatalf("Wake 之前不请求：%+v", h.src.requests)
	}
	h.d.Wake()
	h.d.Step(ctx)
	if _, ok := h.d.DatasetAvailable(DatasetLimitUp); !ok {
		t.Fatal("Wake 之后开始同步")
	}
}

// 服务在盘前启动、还没取过当天全市场异动原因：异动原因记为可用但没有当天数据，看盘页的个股区间照常可取；
// 个股区间返回未授权时隐藏异动原因。
func TestDatasetSyncAnomalyBeforeOpen(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.open = false
	h.now = time.Date(2026, 12, 17, 8, 0, 0, 0, ds.Shanghai)
	h.d.Round(ctx)
	st, ok := h.d.DatasetAvailable(DatasetAnomaly)
	if !ok || st.Date != "" {
		t.Fatalf("没有当天数据但可用：%+v %v", st, ok)
	}
	h.src.set(func(f *fakeDatasetSource) {
		f.errs[DatasetAnomaly] = fmt.Errorf("未获授权：%w", ext.ErrUnauthorized)
	})
	if !h.d.fetchStockHistory(ctx, "600001") {
		t.Fatal("未授权时 6 小时内不再试")
	}
	if _, ok := h.d.DatasetAvailable(DatasetAnomaly); ok {
		t.Fatal("个股区间未授权时隐藏异动原因")
	}
}

// 插件连数据集都列不出（没填 Key）：记为未配置、2 分钟后再看；填好 Key 后下一轮就能取到（不用等 30 分钟）。
func TestDatasetSyncListNotConfiguredThenKeyFilled(t *testing.T) {
	h := newTHSHarness(t)
	ctx := context.Background()
	h.src.set(func(f *fakeDatasetSource) { f.listErr = fmt.Errorf("填写 Key 后启用：%w", ext.ErrNotConfigured) })
	h.d.Round(ctx)
	if st := h.d.Snapshot().Datasets[DatasetLimitUp]; st.Status != DatasetNotConfigured || st.Provider != "ths-finance" {
		t.Fatalf("列不出数据集时记为未配置：%+v", st)
	}
	if len(h.src.requests) != 0 || h.d.Pending(DatasetLimitUp) {
		t.Fatalf("未配置时不拉取、也不算等待中：%+v", h.src.requests)
	}
	h.src.set(func(f *fakeDatasetSource) { f.listErr = nil })
	h.now = h.now.Add(dsConfigEvery)
	if !h.d.dueRound(ctx, h.now) {
		t.Fatal("2 分钟后再看")
	}
	h.d.Round(ctx)
	if _, ok := h.d.DatasetAvailable(DatasetLimitUp); !ok {
		t.Fatal("填好 Key 后下一轮就可用")
	}
}
