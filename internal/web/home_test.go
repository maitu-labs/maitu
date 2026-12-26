package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestParseTencentKeyedHandlesEqualsAndMarket(t *testing.T) {
	body := `v_sh000001="1~上证指数~000001~3412.56~3391.50~3395.00~100~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~0~~20261211103000~21.06~0.62~3420.00~3390.00~3412.56/100/62840000000~100~6284000~~~~~";` +
		"\n" + `v_sz000001="51~平安银行~000001~12.08~12.09~12.10~310306~0~0~12.07~1~0~0~0~0~0~0~0~0~12.08~1~0~0~0~0~0~0~0~0~~20261211103000~-0.01~-0.08~12.20~12.00~12.08/310306/374339872~310306~37434~~~~~";`
	lookup := map[string]keyedQuote{
		"sh000001": {Key: "sh000001", Kind: store.SecStock, Code: "000001"},
		"sz000001": {Key: "sz000001", Kind: store.SecStock, Code: "000001"},
	}
	got := parseTencentKeyed(body, lookup, time.Now())
	if len(got) != 2 {
		t.Fatalf("应解析出两条（键末尾的等号要去掉）：%v", got)
	}
	if got["sh000001"].Price != 3412.56 || got["sz000001"].Price != 12.08 {
		t.Fatalf("上证指数与平安银行不能混：%v / %v", got["sh000001"].Price, got["sz000001"].Price)
	}
	if tencentKey("920001") != "bj920001" || tencentKey("600519") != "sh600519" || tencentKey("300750") != "sz300750" {
		t.Fatal("tencentKey 市场前缀错误")
	}
}

func TestBuildIndustryHeat(t *testing.T) {
	stocks := map[string]job.HomeStock{
		"600036": {Price: 41, PreClose: 40, Amount: 30e8},
		"601398": {Price: 6, PreClose: 6, Amount: 20e8},
		"300750": {Price: 95, PreClose: 100, Amount: 50e8},
		"002074": {Price: 19, PreClose: 20, Amount: 5e8},
		"000001": {Price: 12, PreClose: 12, Amount: 0},  // 没成交不计
		"688981": {Price: 99, PreClose: 0, Amount: 1e8}, // 没有昨收不计
	}
	primary := map[string]store.Board{
		"600036": {Code: "881155", Name: "银行"}, "601398": {Code: "881155", Name: "银行"},
		"300750": {Code: "881279", Name: "电池"}, "002074": {Code: "881279", Name: "电池"},
		"000001": {Code: "881155", Name: "银行"}, "688981": {Code: "881121", Name: "半导体"},
	}
	boards := []tdx.BoardQuote{{Code: "881155", Price: 1010, PreClose: 1000}}
	groups := buildIndustryHeat(stocks, primary, boards, map[string]bool{"002074": true}, false, 24, 1)
	if len(groups) != 2 || groups[0].Name != "电池" || groups[1].Name != "银行" {
		t.Fatalf("按成交额排序：%+v", groups)
	}
	if !groups[0].Estimated || groups[0].Pct > -0.04 || groups[0].Pct < -0.06 {
		t.Fatalf("电池板块没有指数行情时按成交额加权估算：%+v", groups[0])
	}
	if groups[1].Estimated || groups[1].Pct < 0.0099 || groups[1].Pct > 0.0101 {
		t.Fatalf("银行板块用板块指数：%+v", groups[1])
	}
	// 每块只细分 1 只，但自选里的 002074 也放进来。
	if len(groups[0].Stocks) != 2 || groups[0].Stocks[0].Code != "300750" || !groups[0].Stocks[1].Mine || groups[0].Mine != 1 {
		t.Fatalf("块内个股：%+v", groups[0].Stocks)
	}
	mineOnly := buildIndustryHeat(stocks, primary, boards, map[string]bool{"002074": true}, true, 24, 8)
	if len(mineOnly) != 1 || len(mineOnly[0].Stocks) != 1 || mineOnly[0].Stocks[0].Code != "002074" {
		t.Fatalf("只看我的：%+v", mineOnly)
	}
}

func TestRankWatchworthy(t *testing.T) {
	a := watchPreset{preset: screen.Preset{ID: "a", Label: "红利低波"}, track: watchTrack{ExcessCAGR: 0.04}, codes: []string{"601088", "600900", "600519"}, newCodes: map[string]bool{"600900": true}}
	b := watchPreset{preset: screen.Preset{ID: "b", Label: "高成长"}, track: watchTrack{ExcessCAGR: 0.08}, codes: []string{"300750", "601088"}, newCodes: map[string]bool{}}
	got := rankWatchworthy([]watchPreset{a, b}, map[string]bool{"600519": true}, 3)
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	// 先放新入选，再按方案战绩（b 优于 a）和名次补齐；自选里的 600519 排除；601088 只保留战绩更好的 b。
	if got[0].Code != "600900" || !got[0].NewEntry || got[1].Code != "300750" || got[2].Code != "601088" || got[2].Preset != "b" {
		t.Fatalf("排序：%+v", got)
	}
}

func TestMyDayReasonRules(t *testing.T) {
	if r := moveReasons("600519", "贵州茅台", "2026-12-24", 1650, 1500); len(r) != 1 || r[0].Text != "涨停" || r[0].Sev != 3 {
		t.Fatalf("涨停：%+v", r)
	}
	if r := moveReasons("300750", "宁德时代", "2026-12-24", 94, 100); len(r) != 1 || r[0].Sev != 2 || r[0].Tone != "down" {
		t.Fatalf("大跌：%+v", r)
	}
	// 主板 ST 跌 7%：2026-07-06 起是大跌，之前是跌停
	if r := moveReasons("002514", "*ST宝馨", "2026-07-06", 9.3, 10); len(r) != 1 || r[0].Text != "大跌 7.0%" {
		t.Fatalf("放宽后：%+v", r)
	}
	if r := moveReasons("002514", "*ST宝馨", "2026-07-03", 9.3, 10); len(r) != 1 || r[0].Text != "跌停" {
		t.Fatalf("放宽前：%+v", r)
	}
	if r := moveReasons("600036", "招商银行", "2026-12-24", 40.4, 40); len(r) != 0 {
		t.Fatalf("涨 1%% 不算情况：%+v", r)
	}
	closes := make([]float64, 60)
	for i := range closes {
		closes[i] = 100
	}
	if r := maReasons(mydayBase{closes: closes}, 99, 101); len(r) != 1 || r[0].Text != "跌破 60 日线" || r[0].Sev != 2 {
		t.Fatalf("跌破 60 日线：%+v", r)
	}
	if r := maReasons(mydayBase{closes: closes}, 101, 102); len(r) != 0 {
		t.Fatalf("一直在均线上方不算：%+v", r)
	}
	amounts := make([]float64, 20)
	for i := range amounts {
		amounts[i] = 1e8
	}
	intraday := volumeMode{Intraday: true, Day: "2026-12-18", Frac: 0.5, Closed: "2026-12-17"}
	if r, _, _ := (mydayBase{amounts: amounts}).volume("600519", intraday, LiveQuote{Date: "2026-12-18", Amount: 1.6e8}); len(r) != 1 || r[0].Sev != 2 {
		t.Fatalf("半天成交额是全天平均的 1.6 倍 → 同期 3.2 倍：%+v", r)
	}
	if ratio, ok := intradayVolumeRatio(amounts, 1.6e8, 0); ok {
		t.Fatalf("开盘 15 分钟内不判放量：%v", ratio)
	}
	un := unusualReasons(job.CountUnusual([]job.UnusualItem{
		{Unusual: tdx.Unusual{Code: "600519", Time: "10:01:00"}, Text: "大单买入", Dir: 1},
		{Unusual: tdx.Unusual{Code: "600519", Time: "10:05:00"}, Text: "5 分钟涨 1.2%", Dir: 1},
		{Unusual: tdx.Unusual{Code: "600519", Time: "10:03:00"}, Text: "大单买入", Dir: 1},
	}, map[string]bool{"600519": true}), "")
	if r := un["600519"]; len(r) != 1 || r[0].Text != "10:05 5 分钟涨 1.2% 等 3 条" || r[0].Detail != "5 分钟涨 1.2%（共 3 条盘中异动）" || r[0].Sev != 1 || r[0].Time != "10:05" {
		t.Fatalf("异动合并：%+v", r)
	}
	local := time.Date(2026, 12, 11, 10, 0, 0, 0, ds.Shanghai)
	ev := eventReasons([]store.CorporateEvent{{Code: "300308", Type: "lockup", Date: "2026-12-12", Title: "限售股解禁 3.1%"}}, local)
	if r := ev["300308"]; len(r) != 1 || r[0].Text != "明天 限售解禁" || r[0].Sev != 2 {
		t.Fatalf("事件：%+v", r)
	}
	if got := dayStartMS(time.Date(2026, 12, 14, 9, 0, 0, 0, ds.Shanghai)); got != time.Date(2026, 12, 11, 15, 0, 0, 0, ds.Shanghai).UnixMilli() {
		t.Fatal("周一盘前的“今天的消息”从上周五收盘算起")
	}
	thu := time.Date(2026, 12, 10, 15, 0, 0, 0, ds.Shanghai).UnixMilli()
	if dayStartMS(time.Date(2026, 12, 11, 15, 30, 0, 0, ds.Shanghai)) != thu {
		t.Fatal("周五收盘后仍保留周五全天的消息（从周四收盘算起）")
	}
	if dayStartMS(time.Date(2026, 12, 12, 16, 0, 0, 0, ds.Shanghai)) != thu {
		t.Fatal("周六看到的是周五这个交易日的消息")
	}
	if mydayFlagged(mydayRow{Sev: 1, Reasons: []mydayReason{{Kind: "unusual", Sev: 1}}}) || !mydayFlagged(mydayRow{Sev: 1, Reasons: []mydayReason{{Kind: "ma", Sev: 1}}}) {
		t.Fatal("只有零星异动不算有情况，均线等其他原因算")
	}
	rows := []mydayRow{{Code: "a", Sev: 1, Reasons: []mydayReason{{Sev: 1}}}, {Code: "b", Sev: 3, Reasons: []mydayReason{{Sev: 3}}}, {Code: "c"}}
	sortMyDayRows(rows)
	if rows[0].Code != "b" || rows[2].Code != "c" {
		t.Fatalf("严重度排序：%+v", rows)
	}
}

// fakeHomeScan 是首页扫描的假客户端：一页 2 只股票 + 一个行业板块。
type fakeHomeScan struct{}

func (fakeHomeScan) ListPage(start, count uint16) ([]tdx.ListQuote, error) {
	if start > 0 {
		return nil, nil
	}
	return []tdx.ListQuote{
		{Market: tdx.MarketSH, Code: "600519", Price: 1530, PreClose: 1500, High: 1540, Amount: 50e8},
		{Market: tdx.MarketSH, Code: "601088", Price: 41, PreClose: 40, High: 41, Amount: 10e8},
		{Market: tdx.MarketBJ, Code: "920000", Price: 9.64, PreClose: 9, High: 9.8, Amount: 1e8},
	}, nil
}
func (fakeHomeScan) IndustryBoards() ([]tdx.BoardQuote, error) {
	return []tdx.BoardQuote{{Code: "881001", Name: "白酒", Price: 1020, PreClose: 1000}}, nil
}
func (fakeHomeScan) Close() error { return nil }

// 首页接口与 V1 契约：返回的证券都带名称（行业热力、我的今天、值得关注），市场带在没扫完时写清原因而不是给 0。
func TestHomeEndpoints(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "home.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeHomeScan{} })
	// 不让接口懒启动后台扫描循环（否则第一轮扫描与断言赛跑）：测试里用 ScanNow 手动扫。
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		out := map[string]LiveQuote{}
		for _, it := range items {
			out[it.Key] = LiveQuote{Kind: it.Kind, Code: it.Code, Price: 10.5, PreClose: 10, Time: "2026-12-11 10:00:00", Date: "2026-12-11"}
		}
		return out, nil
	}
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()

	// 扫描之前：市场带不给 0，写清“正在扫描”。
	resp := getJSON(t, h, cookies, "/api/home/market").(map[string]any)
	if resp["sufficient"] != false || resp["reason"] == "" {
		t.Fatalf("没扫完时应 sufficient=false 并写原因：%v", resp)
	}
	if idx, _ := resp["indices"].([]any); len(idx) != 6 {
		t.Fatalf("6 个指数：%v", resp["indices"])
	}
	// 行业板块还没同步：热力图说清缺什么、怎么补。
	srv.home.market.ScanNow(ctx)
	heat := getJSON(t, h, cookies, "/api/market/industry-heat").(map[string]any)
	if heat["available"] != false || heat["fix"] != "sync.boards" {
		t.Fatalf("没有行业成分时应提示同步板块：%v", heat)
	}

	if err := st.ReplaceBoardSync(ctx, store.BoardSyncResult{
		Boards:  []store.Board{{Code: "881001", Name: "白酒", Kind: store.BoardIndustry}, {Code: "881002", Name: "煤炭", Kind: store.BoardIndustry}},
		Members: map[string][]string{"881001": {"600519"}, "881002": {"601088"}}, SyncedBoards: []string{"881001", "881002"},
		CompleteKinds: []string{store.BoardIndustry}, UpdatedAt: now.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "601088": "中国神华", "920000": "安徽凤凰"}, now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"600519", "920000"} {
		if err := st.WatchStock(ctx, store.SecStock, c, now); err != nil {
			t.Fatal(err)
		}
	}

	resp = getJSON(t, h, cookies, "/api/home/market").(map[string]any)
	if resp["sufficient"] != true {
		t.Fatalf("扫完后应有家数：%v", resp)
	}
	b, _ := resp["breadth"].(map[string]any)
	if b["total"] != float64(3) || b["up"] != float64(3) {
		t.Fatalf("家数：%v", b)
	}

	heat = getJSON(t, h, cookies, "/api/market/industry-heat").(map[string]any)
	groups, _ := heat["groups"].([]any)
	if heat["available"] != true || len(groups) != 2 {
		t.Fatalf("行业热力：%v", heat)
	}
	checkNames := func(label string, items []map[string]any) {
		t.Helper()
		if len(items) == 0 {
			t.Fatalf("%s：没有证券项，契约没有被检验", label)
		}
		for _, it := range items {
			code, _ := it["code"].(string)
			name, _ := it["name"].(string)
			if code == "" || name == "" || name == code {
				t.Errorf("%s：证券项名称不合规 %v", label, it)
			}
		}
	}
	var heatStocks []map[string]any
	for _, g := range groups {
		heatStocks = append(heatStocks, listAt("stocks")(g)...)
	}
	checkNames("industry-heat", heatStocks)

	srv.home.myday.invalidate()
	myday := getJSON(t, h, cookies, "/api/home/my-day")
	checkNames("my-day", listAt("rows")(myday))
	raw, _ := json.Marshal(myday)
	var md mydayResponse
	if err := json.Unmarshal(raw, &md); err != nil {
		t.Fatal(err)
	}
	if md.Counts["mine"] != 2 || md.Holdings.Available || md.Holdings.Note == "" {
		t.Fatalf("自选 2 只、没有模拟盘账户：%+v", md)
	}
	for _, row := range md.Rows {
		if row.Pct == nil || *row.Pct < 0.049 || *row.Pct > 0.051 {
			t.Fatalf("报价：%+v", row)
		}
		if len(row.Reasons) == 0 || row.Reasons[0].Kind != "move" {
			t.Fatalf("涨 5%% 应有“大涨”原因：%+v", row)
		}
	}

	// 值得关注：方案没有战绩时不推荐，写清原因。
	ww := getJSON(t, h, cookies, "/api/home/watchworthy").(map[string]any)
	if ww["sufficient"] != false || ww["reason"] == "" {
		t.Fatalf("没有方案战绩时不推荐：%v", ww)
	}
	if code := do(h, http.MethodGet, "/api/home/watchworthy", "", nil, "").Code; code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401：%d", code)
	}
}

func calendarAndMyDay(t *testing.T, seed func(*store.Store, time.Time)) (int, map[string][]mydayReason) {
	t.Helper()
	srv, st, h, cookies := newCloudTestServer(t)
	now := srv.now().In(ds.Shanghai)
	srv.home.quotes = func(context.Context, []keyedQuote, time.Time) (map[string]LiveQuote, error) { return nil, nil }
	seed(st, now)
	cal := getJSON(t, h, cookies, "/api/calendar/events").(map[string]any)
	raw, _ := json.Marshal(getJSON(t, h, cookies, "/api/home/my-day"))
	var resp mydayResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	out := map[string][]mydayReason{}
	for _, r := range resp.Rows {
		for _, reason := range r.Reasons {
			if reason.Kind == "event" {
				out[r.Code] = append(out[r.Code], reason)
			}
		}
	}
	return len(cal["items"].([]any)), out
}

func TestMyDayCalendarQuery(t *testing.T) {
	n, got := calendarAndMyDay(t, func(st *store.Store, now time.Time) {
		ctx := t.Context()
		if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SavePortfolio(ctx, store.Portfolio{Items: []store.PortfolioItem{{Kind: store.SecFund, Code: "510300"}}}, now); err != nil {
			t.Fatal(err)
		}
		var rows []store.CorporateEvent
		add := func(kind, code, typ string, d int) {
			rows = append(rows, store.CorporateEvent{Kind: kind, Code: code, Type: typ, Date: now.AddDate(0, 0, d).Format(time.DateOnly), Title: typ, Source: "csv"})
		}
		add("stock", "600519", "lockup", 1)
		add("stock", "600519", "lockup", 2)
		add("stock", "600519", "holder_trade", 0)
		add("stock", "600519", "institution_survey", 0)
		add("stock", "600519", "earnings_forecast", 8)
		add("fund", "510300", "buyback", 7)
		add("stock", "510300", "lockup", 0)
		if err := st.ImportCorporateEvents(ctx, rows, now); err != nil {
			t.Fatal(err)
		}
	})
	if n != 6 || len(got["600519"]) != 1 || got["600519"][0].Text != "明天 限售解禁" || got["600519"][0].Sev != 2 || len(got["510300"]) != 1 || got["510300"][0].Sev != 1 {
		t.Fatalf("日历=%d 今日=%+v", n, got)
	}
}
