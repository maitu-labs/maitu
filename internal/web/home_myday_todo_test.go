package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// v11-P2：异动标签写最近一条的时间、内容和总条数，不再只写“异动 ×N”；价格留在悬停里，上一交易日的写上日期。
func TestUnusualReasonsSayLatest(t *testing.T) {
	item := func(clock, text string) job.UnusualItem {
		return job.UnusualItem{Unusual: tdx.Unusual{Code: "601398", Time: clock}, Text: text, Dir: -1}
	}
	for _, c := range []struct {
		name, day, text, detail string
		items                   []job.UnusualItem
	}{
		{"多条取最近一条", "", "14:32 大单卖出 1.8 万手 等 2 条", "8.98 元大单卖出 1.8 万手（共 2 条盘中异动）",
			[]job.UnusualItem{item("14:32:10", "8.98 元大单卖出 1.8 万手"), item("10:01:00", "9.01 元挂出 955 手大买单")}},
		{"只有一条不写条数", "", "10:17 挂出 1550 手大卖单", "95.00 元挂出 1550 手大卖单", []job.UnusualItem{item("10:17:00", "95.00 元挂出 1550 手大卖单")}},
		{"开头不是价格的原样写", "", "14:47 低位反弹，涨 1.74%", "低位反弹，涨 1.74%", []job.UnusualItem{item("14:47:00", "低位反弹，涨 1.74%")}},
		{"上一交易日的写日期", "12-24", "12-24 14:47 加速下跌", "加速下跌", []job.UnusualItem{item("14:47:00", "加速下跌")}},
	} {
		r := unusualReasons(job.CountUnusual(c.items, map[string]bool{"601398": true}), c.day)["601398"]
		if len(r) != 1 || r[0].Text != c.text || r[0].Detail != c.detail {
			t.Errorf("%s：%+v", c.name, r)
		}
	}
}

// v11-P2：今天跌停、涨停的排最前面，原因条数更多、同样是“马上看”的告警也排在后面。
func TestMyDayLimitRowsFirst(t *testing.T) {
	alert := mydayRow{Code: "alert", Group: mydayGroupHold, Sev: 3, Reasons: []mydayReason{{Kind: "alert", Sev: 3}, {Kind: "news", Sev: 2}, {Kind: "ma", Sev: 1}}}
	limit := func(code string) mydayRow {
		return mydayRow{Code: code, Sev: 3, Reasons: []mydayReason{{Kind: "move", Sev: 3}}}
	}
	rows := []mydayRow{alert, limit("down"), {Code: "big", Sev: 2, Reasons: []mydayReason{{Kind: "move", Sev: 2}}}, limit("up")}
	sortMyDayRows(rows)
	var got []string
	for _, r := range rows {
		got = append(got, r.Code)
	}
	if s := strings.Join(got, ","); s != "down,up,alert,big" {
		t.Fatalf("顺序：%s", s)
	}
}

// v11-P2：没有自选和持仓的账户也要看到待审批提案；处理掉以后同一分钟内再取就没有了（不受“我的”缓存影响）；自动模拟的不算。
func TestMyDayPendingProposals(t *testing.T) {
	h, st := newTestServerStore(t)
	req := strategyRequester(t, h)
	ctx := t.Context()
	now := time.Now()
	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "提案测试", Cash: 10000, Start: "2026-11-30", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	const key = "builtin:thermo-valuation"
	if _, err := st.ReplaceSimBindings(ctx, account, []store.SimBinding{
		{StrategyKey: key, AllocPct: 0.3, Mode: store.SimFollowProposal}, {StrategyKey: "builtin:ma200", AllocPct: 0.3, Mode: store.SimFollowAuto},
	}, now); err != nil {
		t.Fatal(err)
	}
	read := func() []mydayProposal {
		var out mydayResponse
		if err := json.Unmarshal(req("GET", "/api/home/my-day", "", 200), &out); err != nil {
			t.Fatal(err)
		}
		return out.Proposals
	}
	if got := read(); len(got) != 0 {
		t.Fatalf("没有提案时不带这个字段：%+v", got)
	}
	plan := json.RawMessage(`{"orders":[{"code":"510300","side":"buy","qty":100}]}`)
	saved, err := st.SaveSimProposal(ctx, store.SimProposal{AccountID: account, StrategyKey: key, SignalDate: "2026-12-25", Plan: plan, Mode: store.SimFollowProposal, Status: "pending"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSimProposal(ctx, store.SimProposal{AccountID: account, StrategyKey: "builtin:ma200", SignalDate: "2026-12-25", Plan: plan, Mode: store.SimFollowAuto, Status: "pending"}, now); err != nil {
		t.Fatal(err)
	}
	want := mydayProposal{ID: saved.ID, AccountID: account, AccountName: "提案测试", Strategy: "估值档持仓", SignalDate: "2026-12-25", Orders: 1}
	if got := read(); len(got) != 1 || got[0] != want {
		t.Fatalf("待审批提案：%+v", got)
	}
	// 另一个账户跟踪同一条策略：两份都列出来，各带各的账户；忽略其中一份不影响另一份。
	other, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "另一个账户", Cash: 10000, Start: "2026-11-30", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceSimBindings(ctx, other, []store.SimBinding{{StrategyKey: key, AllocPct: 0.3, Mode: store.SimFollowProposal}}, now); err != nil {
		t.Fatal(err)
	}
	second, err := st.SaveSimProposal(ctx, store.SimProposal{AccountID: other, StrategyKey: key, SignalDate: "2026-12-25", Plan: plan, Mode: store.SimFollowProposal, Status: "pending"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 2 || got[0].ID != second.ID || got[0].AccountName != "另一个账户" || got[1] != want {
		t.Fatalf("两个账户的提案：%+v", got)
	}
	req("POST", fmt.Sprintf("/api/sim/accounts/%d/proposals/%d/dismiss", other, second.ID), "{}", 200)
	if got := read(); len(got) != 1 || got[0] != want {
		t.Fatalf("只处理了另一个账户的：%+v", got)
	}
	if err := st.ResolveSimProposal(ctx, account, saved.ID, "dismissed", "用户忽略", now); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 0 {
		t.Fatalf("忽略后马上消失：%+v", got)
	}
}

// v11-P2：首页依据和策略库是同一条策略、同一份摘要。
func TestHomeStrategyMatchesLibrary(t *testing.T) {
	h, st := newTestServerStore(t)
	req := strategyRequester(t, h)
	// 测试服务用的是没调过的初始参数，不对应任何一条策略：404，页面不写依据。零配置新装写入的是推荐参数，对应“估值档持仓”。
	req("GET", "/api/strategies/home", "", 404)
	if err := st.SaveParams(t.Context(), job.DefaultPositionRuleName, engine.CalibratedParams(), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	check := func(key string) {
		t.Helper()
		var got registry.Strategy
		if err := json.Unmarshal(req("GET", "/api/strategies/home", "", 200), &got); err != nil {
			t.Fatal(err)
		}
		item := findStrategyItem(listStrategiesFor(t, req, "").Items, got.Key)
		if item == nil || got.Key != key {
			t.Fatalf("首页在用的策略应为 %s：%+v", key, got)
		}
		// 单条接口带完整 spec，后台排队状态随时会变，其余字段逐项相同。
		got.Spec, got.Backtest, got.Check, got.Pending, got.PendingNote = nil, nil, nil, false, ""
		item.Backtest, item.Check, item.Pending, item.PendingNote = nil, nil, false, ""
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(item)
		if string(a) != string(b) {
			t.Fatalf("和策略库不一致：\n%s\n%s", a, b)
		}
	}
	check("builtin:thermo-valuation")
	// 用户自己的大盘择时在用时也一样，首页参数版本和策略版本必须相同（页面据此判断仓位和依据是不是同一版）。
	mine := engine.CalibratedParams()
	mine.CheapBelow = 25
	sid, err := st.CreateThermoStrategy(t.Context(), "我的择时", mine, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveParams(t.Context(), "我的择时", mine, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	check("thermo:" + sid)
	var overview struct {
		ParamsVersion string `json:"paramsVersion"`
	}
	if err := json.Unmarshal(req("GET", "/api/overview?recent=60", "", 200), &overview); err != nil {
		t.Fatal(err)
	}
	var got registry.Strategy
	if err := json.Unmarshal(req("GET", "/api/strategies/home", "", 200), &got); err != nil || got.SpecVersion != overview.ParamsVersion {
		t.Fatalf("版本：策略 %s，仓位 %s，%v", got.SpecVersion, overview.ParamsVersion, err)
	}
}

// shMonitor 只有沪市有异动（fakeTDXClient 不分市场，两市会各返回一遍）。
type shMonitor struct{ *fakeTDXClient }

func (m shMonitor) Unusual(market uint8, start, count uint32) ([]tdx.Unusual, error) {
	if market != 1 {
		return nil, nil
	}
	return m.fakeTDXClient.Unusual(market, start, count)
}

// v11-P2：自选和持仓的异动合计超过 200 条后，再来一条也要认得出变化，总数和最近一条都按全部算。
func TestMyDayUnusualBeyond200(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	for _, code := range []string{"600519", "601398"} {
		if err := st.WatchStock(ctx, store.SecStock, code, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	list := make([]tdx.Unusual, 0, 201)
	for i := range 200 {
		code := "600519"
		if i%2 == 1 {
			code = "601398"
		}
		list = append(list, tdx.Unusual{Market: 1, Code: code, Type: 0x03, Time: fmt.Sprintf("10:%02d:%02d", i/60, i%60), Desc: "主力买入", Value: "10.00/200000"})
	}
	use := func(items []tdx.Unusual) {
		mon := job.NewTDXMonitor(st)
		mon.SetNewClient(func() (tdx.MonitorClient, error) { return shMonitor{&fakeTDXClient{unusual: items}}, nil })
		t.Cleanup(func() { mon.Close() })
		srv.tdxMonitor = mon
		for range 50 { // 等后台采完第一轮
			if res, _ := mon.UnusualByCode(ctx, nil); res.Available && !res.Warming {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("异动没有采到")
	}
	use(list)
	before := srv.mydaySignature(ctx)
	if again := srv.mydaySignature(ctx); again != before {
		t.Fatalf("没有新异动时指纹不变：\n%s\n%s", before, again)
	}
	use(append(list, tdx.Unusual{Market: 1, Code: "600519", Type: 0x03, Time: "14:09:00", Desc: "主力卖出", Value: "10.00/115900"}))
	if after := srv.mydaySignature(ctx); after == before {
		t.Fatal("第 201 条到了，指纹没变，页面不会重取")
	}
	srv.home.myday.invalidate()
	resp, err := srv.loadMyDay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range resp.Rows {
		for _, r := range row.Reasons {
			if r.Kind == "unusual" {
				got[row.Code] = r.Text
			}
		}
	}
	if !strings.HasSuffix(got["600519"], "14:09 大单卖出 1159 手 等 101 条") || !strings.HasSuffix(got["601398"], " 等 100 条") {
		t.Fatalf("标签：%v", got)
	}
}
