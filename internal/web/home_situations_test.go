package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// fakeSituationSource 是测试用的 dataset_source：行日期跟随请求的交易日。
type fakeSituationSource struct {
	mu       sync.Mutex
	err      error
	failOnly string // 非空时 err 只作用于这个数据集
}

func (f *fakeSituationSource) Name() string { return "ths-finance" }

func (f *fakeSituationSource) Datasets(context.Context) ([]ds.DatasetInfo, error) {
	var out []ds.DatasetInfo
	for _, id := range []string{job.DatasetLimitUp, job.DatasetLimitDown, job.DatasetLimitBreak, job.DatasetLadder, job.DatasetStats, job.DatasetAnomaly} {
		out = append(out, ds.DatasetInfo{ID: id, History: ds.DatasetHistoryDate})
	}
	return out, nil
}

func (f *fakeSituationSource) Fetch(_ context.Context, req ds.DatasetRequest) (ds.DatasetPage, error) {
	f.mu.Lock()
	err := f.err
	if f.failOnly != "" && f.failOnly != req.Dataset {
		err = nil
	}
	f.mu.Unlock()
	if err != nil {
		return ds.DatasetPage{}, err
	}
	day := req.Date
	if day == "" {
		day = req.To
	}
	var rows []ds.DatasetRow
	switch req.Dataset {
	case job.DatasetLimitUp:
		rows = []ds.DatasetRow{
			{"date": day, "code": "600001", "name": "甲股份", "reason": "<b>机器人</b>", "firstTime": "09:31:05", "sealAmount": 1.2e8, "boardText": "3天2板", "boardCount": int64(2),
				"maxSealAmount": 4e8, "isSt": false, "isNew": false},
			{"date": day, "code": "600002", "reason": "首板", "isSt": true}, // 没有名称：用本地名称补
			{"date": day, "code": "600003", "name": "丙", "boardCount": int64(5)},
		}
	case job.DatasetLimitBreak:
		rows = []ds.DatasetRow{{"date": day, "code": "600004", "name": "丁", "openCount": int64(3), "firstTime": "10:02"}}
	case job.DatasetLimitDown:
		rows = []ds.DatasetRow{{"date": day, "code": "600005", "name": "戊", "firstTime": "13:30"}}
	case job.DatasetAnomaly:
		rows = []ds.DatasetRow{{"date": day, "code": "600004", "time": "10:05", "reason": "资金分歧"}}
	case job.DatasetStats:
		rows = []ds.DatasetRow{{"date": day, "limitUp": int64(3), "touchedLimitUp": int64(4), "promotion2": 0.35, "promotion4": 0.2}}
	}
	return ds.DatasetPage{Rows: rows, AsOf: 1797500000000}, nil
}

func installFakeSituations(t *testing.T, srv *Server, src *fakeSituationSource) *job.DatasetSync {
	t.Helper()
	ds.UpsertDataset("ths-finance", func(ds.Env) (ds.DatasetSource, error) { return src, nil })
	t.Cleanup(func() { ds.UnregisterDataset("ths-finance") })
	// 固定在一个交易日的盘中（周三 10:00），显示日就是当天。
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, ds.Shanghai)
	srv.now = func() time.Time { return now }
	dsync := job.NewDatasetSync(srv.store)
	dsync.SetClock(srv.now)
	srv.datasets = dsync
	return dsync
}

func getRaw(t *testing.T, h http.Handler, cookies []*http.Cookie, path string) string {
	t.Helper()
	w := do(h, http.MethodGet, path, "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

func TestHomeSituationsHiddenWithoutProvider(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	// 没有同步器、没有提供方：只回 available=false，不带任何提供方字样。
	for _, setup := range []func(){
		func() { srv.datasets = nil },
		func() { srv.datasets = job.NewDatasetSync(srv.store) },
	} {
		setup()
		raw := getRaw(t, h, cookies, "/api/home/situations")
		if strings.Contains(raw, "同花顺") || !strings.Contains(raw, `"available":false`) {
			t.Fatalf("没装插件时不可用、不出现提供方名称：%s", raw)
		}
		raw = getRaw(t, h, cookies, "/api/securities/stock/600001/situations")
		if strings.Contains(raw, "同花顺") || !strings.Contains(raw, `"available":false`) {
			t.Fatalf("个股同样隐藏：%s", raw)
		}
	}
}

func TestHomeSituationsNotConfiguredHidden(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	src := &fakeSituationSource{err: fmt.Errorf("填写 Key 后启用：%w", ext.ErrNotConfigured)}
	dsync := installFakeSituations(t, srv, src)
	dsync.Round(context.Background())
	raw := getRaw(t, h, cookies, "/api/home/situations")
	if strings.Contains(raw, "同花顺") || !strings.Contains(raw, `"available":false`) {
		t.Fatalf("未配置时隐藏：%s", raw)
	}
}

func TestHomeSituationsMergedAndMineFirst(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	ctx := context.Background()
	if err := st.WatchStock(ctx, store.SecStock, "600005", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"600002": "乙科技"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	dsync := installFakeSituations(t, srv, &fakeSituationSource{})
	dsync.Round(ctx)
	var resp situationsResponse
	if err := json.Unmarshal([]byte(getRaw(t, h, cookies, "/api/home/situations")), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Available || resp.Total != 5 || resp.Attribution != "数据由同花顺金融数据 API 提供" || resp.AsOf == "" {
		t.Fatalf("可用、署名、数据时间：%+v", resp)
	}
	if *resp.Summary.LimitUp != 3 || *resp.Summary.LimitBreak != 1 || *resp.Summary.LimitDown != 1 || *resp.Summary.MaxBoard != 5 {
		t.Fatalf("摘要：%+v", resp.Summary)
	}
	// T2b：封板率没给时用涨停数 ÷ 触及涨停家数；晋级率只给有值的档位。
	sum := resp.Summary
	if sum.SealRate == nil || *sum.SealRate != 0.75 || sum.Promotion2 == nil || *sum.Promotion2 != 0.35 || sum.Promotion3 != nil || sum.Promotion4 == nil || sum.Promotion5Plus != nil {
		t.Fatalf("涨停统计摘要：%+v", sum)
	}
	if resp.Items[0].Code != "600005" || !resp.Items[0].Mine || resp.MineCount != 1 {
		t.Fatalf("自选排在最前：%+v", resp.Items[0])
	}
	if resp.Items[1].Code != "600003" || resp.Items[2].Code != "600001" {
		t.Fatalf("涨停按连板数从高到低：%+v", resp.Items[1:3])
	}
	by := map[string]situationItem{}
	for _, it := range resp.Items {
		by[it.Code] = it
	}
	if a := by["600001"]; a.Reason != "<b>机器人</b>" || a.BoardText != "3天2板" || a.SealAmount == nil || a.Tags[0].Text != "涨停 09:31" {
		t.Fatalf("涨停原因原样给出（前端纯文本渲染）、几天几板、封单：%+v", a)
	}
	if b := by["600002"]; b.Name != "乙科技" || b.SealAmount != nil || b.MaxSealAmount != nil || !b.ST {
		t.Fatalf("没名称时用本地名称补，缺失字段不补 0，ST 标出：%+v", b)
	}
	if a := by["600001"]; a.MaxSealAmount == nil || *a.MaxSealAmount != 4e8 || a.ST || a.IsNew {
		t.Fatalf("封单峰值：%+v", a)
	}
	if d := by["600004"]; d.Kind != store.LimitKindBreak || d.Tags[0].Text != "炸板 3 次 10:02" || d.Anomaly != "资金分歧" {
		t.Fatalf("炸板与异动原因：%+v", d)
	}
	// 个股：近 30 天上过的池子与异动原因。
	raw := getRaw(t, h, cookies, "/api/securities/stock/600004/situations")
	var stock stockSituationsResponse
	if err := json.Unmarshal([]byte(raw), &stock); err != nil {
		t.Fatal(err)
	}
	if !stock.Available || len(stock.Pools) != 1 || stock.Pools[0].Kind != store.LimitKindBreak || len(stock.Anomalies) != 1 {
		t.Fatalf("个股：%s", raw)
	}
	// 插件卸载：库里的行还在，但不再显示。
	ds.UnregisterDataset("ths-finance")
	if raw := getRaw(t, h, cookies, "/api/home/situations"); !strings.Contains(raw, `"available":false`) {
		t.Fatalf("卸载后隐藏：%s", raw)
	}
}

// T2：涨停原因、异动原因只进外部文本（诊断事实包）与工具输出的不可信分隔块。
// 上游临时不可用：保留上次的数据并标出 lagging（T3 实测上游连续 504 时首页卡停在旧数据上，只看数据时间察觉不到）；恢复后去掉。
func TestHomeSituationsLaggingAfterUpstreamFailure(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	src := &fakeSituationSource{}
	dsync := installFakeSituations(t, srv, src)
	ctx := context.Background()
	dsync.Round(ctx)
	var resp situationsResponse
	if err := json.Unmarshal([]byte(getRaw(t, h, cookies, "/api/home/situations")), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Available || resp.Lagging {
		t.Fatalf("正常同步：%+v", resp)
	}
	src.mu.Lock()
	src.err = fmt.Errorf("同花顺接口暂时不可用（HTTP 504）：%w", ext.ErrUpstreamDown)
	src.mu.Unlock()
	dsync.Round(ctx)
	resp = situationsResponse{}
	if err := json.Unmarshal([]byte(getRaw(t, h, cookies, "/api/home/situations")), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Available || !resp.Lagging || len(resp.Items) == 0 {
		t.Fatalf("上游失败时保留上次的数据并标出 lagging：%+v", resp)
	}
	src.mu.Lock()
	src.err = nil
	src.mu.Unlock()
	dsync.Round(ctx)
	resp = situationsResponse{}
	if err := json.Unmarshal([]byte(getRaw(t, h, cookies, "/api/home/situations")), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Lagging {
		t.Fatalf("恢复后不再 lagging：%+v", resp)
	}
	// 只有炸板池失败（涨停池、跌停池这一轮都成功了）：同样标出。
	src.mu.Lock()
	src.failOnly = job.DatasetLimitBreak
	src.err = fmt.Errorf("同花顺接口暂时不可用（HTTP 504）：%w", ext.ErrUpstreamDown)
	src.mu.Unlock()
	dsync.Round(ctx)
	resp = situationsResponse{}
	if err := json.Unmarshal([]byte(getRaw(t, h, cookies, "/api/home/situations")), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Lagging || !resp.Available {
		t.Fatalf("只有炸板池失败时也要标出 lagging：%+v", resp)
	}
}

// 第一次打开个股：后台补取近 30 天异动原因时返回 pending，前端过几秒再取一次；补取完成后不再 pending。
// 没有任何数据时也只带 pending，不出现提供方名称。
func TestStockSituationsPendingWhileFetching(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	dsync := installFakeSituations(t, srv, &fakeSituationSource{})
	dsync.Round(context.Background())
	var first stockSituationsResponse
	raw := getRaw(t, h, cookies, "/api/securities/stock/600009/situations")
	if err := json.Unmarshal([]byte(raw), &first); err != nil {
		t.Fatal(err)
	}
	if !first.Pending {
		t.Fatalf("第一次打开时后台开始补取：%s", raw)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var r stockSituationsResponse
		raw = getRaw(t, h, cookies, "/api/securities/stock/600009/situations")
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		if !r.Pending {
			if strings.Contains(raw, "同花顺") && !r.Available {
				t.Fatalf("没有数据时不出现提供方名称：%s", raw)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("补取完成后不再 pending：%s", raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSituationsReachAIOnlyAsUntrusted(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	ctx := context.Background()
	dsync := installFakeSituations(t, srv, &fakeSituationSource{})
	dsync.Round(ctx)
	lines := srv.stockSituationTexts(ctx, "600001", "2026-12-01", 6)
	if len(lines) != 1 || !strings.Contains(lines[0], "涨停 2026-12-16（3天2板）：<b>机器人</b>") {
		t.Fatalf("外部文本行：%q", lines)
	}
	p := stockDiagPackFrom(stockDiagInput{Code: "600001", Day: "2026-12-16", Row: &store.ScreenerRow{Date: "2026-12-16"}, Situations: lines})
	found := false
	for _, e := range p.External {
		found = found || strings.Contains(e, "机器人")
	}
	for _, f := range p.Facts {
		if strings.Contains(f.Text, "机器人") || strings.Contains(f.Label, "机器人") {
			t.Fatalf("第三方文本不进事实：%+v", f)
		}
	}
	if !found {
		t.Fatalf("诊断外部文本里有涨停原因：%q", p.External)
	}
	out, err := aiToolBackend{s: srv}.StockNewsEvents(ctx, "600001", 30, 10)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"limitPools"`) || !strings.Contains(string(b), "UNTRUSTED") {
		t.Fatalf("工具输出带涨停池且包不可信分隔块：%s", b)
	}
	if strings.Contains(strings.ReplaceAll(string(b), "<<<UNTRUSTED", ""), `"reason":"<b>`) {
		t.Fatalf("原因不能裸露：%s", b)
	}
}

// T2：涨停很多的日子，炸板、跌停和只有异动的股票也要列出来；通达信异动并进已在池子里的股票。
func TestBuildSituationsMergesUnusualAndCapsPerKind(t *testing.T) {
	var rows []store.LimitPoolRow
	for i := 0; i < 60; i++ {
		rows = append(rows, store.LimitPoolRow{Date: "2026-12-16", Kind: store.LimitKindUp, Code: fmt.Sprintf("600%03d", i), FirstTime: "10:00"})
	}
	rows = append(rows,
		store.LimitPoolRow{Date: "2026-12-16", Kind: store.LimitKindBreak, Code: "000100"},
		store.LimitPoolRow{Date: "2026-12-16", Kind: store.LimitKindDown, Code: "000200"},
		store.LimitPoolRow{Date: "2026-12-16", Kind: store.LimitKindUp, Code: "000300"}, // 自选
	)
	unusual := []job.UnusualItem{
		{Unusual: tdx.Unusual{Code: "600001", Time: "10:01:00"}, Text: "封涨停", Dir: 1},
		{Unusual: tdx.Unusual{Code: "300001", Time: "10:05:00"}, Text: "快速拉升", Dir: 1},
		{Unusual: tdx.Unusual{Code: "300001", Time: "10:07:00"}, Text: "大单买入", Dir: 1},
	}
	out := buildSituations(situationsInput{Rows: rows, Unusual: unusual, UnusualOK: true, Mine: map[string]bool{"000300": true},
		Anomalies: []store.Anomaly{{Code: "300001", Reason: "新", Time: "10:08"}, {Code: "300001", Reason: "旧", Time: "09:00"}}})
	if out.counts[store.LimitKindUp] != 61 || out.unusualOnly != 1 || len(out.items) != 64 {
		t.Fatalf("计数：%+v 共 %d 只", out.counts, len(out.items))
	}
	if out.items[0].Code != "000300" {
		t.Fatalf("自选在最前：%+v", out.items[0])
	}
	by := map[string]situationItem{}
	for _, it := range out.items {
		by[it.Code] = it
	}
	if u := by["600001"]; len(u.Tags) != 2 || u.Tags[1].Kind != "unusual" || u.Unusual != "封涨停" || u.Kind != store.LimitKindUp {
		t.Fatalf("池子里的股票只加一个异动标签：%+v", u)
	}
	if u := by["300001"]; u.Kind != "unusual" || u.Tags[0].Text != "异动 ×2" || u.Unusual != "大单买入" || u.Anomaly != "新" {
		t.Fatalf("只有异动的股票：%+v", u)
	}
	capped := capSituations(out.items)
	kinds := map[string]int{}
	for _, it := range capped {
		kinds[it.Kind]++
	}
	if kinds[store.LimitKindUp] != 21 || kinds[store.LimitKindBreak] != 1 || kinds[store.LimitKindDown] != 1 || kinds["unusual"] != 1 {
		t.Fatalf("按类别截断后炸板、跌停、异动都在（涨停 20 只 + 自选 1 只）：%v", kinds)
	}
}
