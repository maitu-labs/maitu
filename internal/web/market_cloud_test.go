package web

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// ---- 纯函数 ----

func TestBuildCloudModel(t *testing.T) {
	stocks := map[string]job.HomeStock{
		"601398": {Market: tdx.MarketSH, Price: 7.7, PreClose: 7, High: 7.7, Low: 7, Amount: 10e8, TotalMV: 2.7e12, FloatMV: 2e12},
		"600036": {Market: tdx.MarketSH, Price: 39, PreClose: 40, High: 40, Low: 38.8, Amount: 20e8, TotalMV: 1e12, FloatMV: 0.8e12},
		"688981": {Market: tdx.MarketSH, Price: 100, PreClose: 100, High: 101, Low: 99, Amount: 30e8, TotalMV: 8e11, FloatMV: 2e11},
		"300001": {Market: tdx.MarketSZ, Price: 0, PreClose: 10, Amount: 0, TotalMV: 1e9, FloatMV: 1e9}, // 停牌
		"920000": {Market: tdx.MarketBJ, Price: 11, PreClose: 10, High: 11, Low: 10, Amount: 1e8},       // 没有主行业、没有估值
	}
	primary := map[string]store.Board{
		"601398": {Code: "881386", Name: "全国性银行"},
		"600036": {Code: "881386", Name: "全国性银行"},
		"688981": {Code: "881319", Name: "半导体"},
		"300001": {Code: "881999", Name: "孤儿行业"}, // 推不出一级 → 一级“其他”
	}
	in := cloudModelInput{
		Stocks: stocks, Names: map[string]string{"601398": "工商银行"}, Primary: primary,
		Parent:  map[string]string{"881386": "881385", "881319": "881318"},
		L1Names: map[string]string{"881385": "银行", "881318": "电子"},
		L2Pct:   map[string]float64{"881386": 0.05},
		L1Pct:   map[string]float64{"881318": -0.01},
		Size:    "mv",
	}
	m := buildCloudModel(in)
	if m.Count != 5 || m.Breadth.Up != 2 || m.Breadth.Down != 1 || m.Breadth.Flat != 1 || m.Breadth.Halted != 1 || m.NoSize != 1 {
		t.Fatalf("汇总=%+v", m)
	}
	if len(m.Groups) != 3 || m.Groups[0].Code != "881385" || m.Groups[len(m.Groups)-1].Code != cloudOther {
		t.Fatalf("一级按面积排序、“其他”最后：%+v", m.Groups)
	}
	bank := m.Groups[0]
	if bank.Children[0].Est || bank.Children[0].Pct != 0.05 {
		t.Fatalf("二级有板块指数时不估算：%+v", bank.Children[0])
	}
	// 一级“银行”没有板块指数 → 按流通市值加权：(0.1×2e12 − 0.025×0.8e12) ÷ 2.8e12，并标 est。
	want := (0.1*2e12 - 0.025*0.8e12) / 2.8e12
	if !bank.Est || math.Abs(bank.Pct-roundTo(want, 5)) > 1e-9 {
		t.Fatalf("一级加权估算：%+v want %v", bank, want)
	}
	if bank.Up != 1 || bank.Down != 1 || bank.Count != 2 {
		t.Fatalf("一级家数：%+v", bank)
	}
	rows := bank.Children[0].Stocks
	if len(rows) != 2 || rows[0][0] != "601398" || rows[0][1] != "工商银行" || rows[0][2] != 0.1 {
		t.Fatalf("个股数组按面积降序：%v", rows)
	}
	other := m.Groups[len(m.Groups)-1]
	if other.Name != cloudOtherName || other.Count != 2 || len(other.Children) != 2 {
		t.Fatalf("其他：%+v", other)
	}
	for _, c := range other.Children {
		for _, r := range c.Stocks {
			if r[0] == "300001" && (r[2] != nil || r[7] != nil || r[3] != 10.0) {
				t.Fatalf("停牌股涨跌、振幅为 null，现价用昨收：%v", r)
			}
			if r[0] == "920000" && (r[5] != nil || r[6] != nil) {
				t.Fatalf("没有估值的市值为 null：%v", r)
			}
		}
	}
	// 一级“电子”用板块指数；范围过滤后不传板块指数 → 全部按加权估算。
	for _, g := range m.Groups {
		if g.Code == "881318" && (g.Est || g.Pct != -0.01) {
			t.Fatalf("电子：%+v", g)
		}
	}
	in.L2Pct, in.L1Pct = nil, nil
	in.Keep = func(code string, st job.HomeStock) bool { return st.Market == tdx.MarketSH && code != "688981" }
	m = buildCloudModel(in)
	if m.Count != 2 || len(m.Groups) != 1 || !m.Groups[0].Est || math.Abs(m.Groups[0].Pct-roundTo(want, 5)) > 1e-9 {
		t.Fatalf("范围过滤与加权估算：%+v want pct %v", m.Groups, want)
	}
}

func TestCloudScopeMatch(t *testing.T) {
	sh := job.HomeStock{Market: tdx.MarketSH}
	sz := job.HomeStock{Market: tdx.MarketSZ}
	bj := job.HomeStock{Market: tdx.MarketBJ}
	cases := []struct {
		key, code string
		st        job.HomeStock
		want      bool
	}{
		{"sh", "600519", sh, true}, {"sh", "688981", sh, true}, {"sh", "000001", sz, false},
		{"sz", "000001", sz, true}, {"sz", "300750", sz, true}, {"sz", "920000", bj, false},
		{"cyb", "300750", sz, true}, {"cyb", "301001", sz, true}, {"cyb", "000001", sz, false},
		{"kcb", "688981", sh, true}, {"kcb", "689009", sh, true}, {"kcb", "600519", sh, false},
		{"bj", "920000", bj, true}, {"bj", "830799", bj, true}, {"bj", "600519", sh, false},
	}
	for _, c := range cases {
		if got := cloudScopeMatch(c.key, c.code, c.st); got != c.want {
			t.Errorf("%s %s = %v want %v", c.key, c.code, got, c.want)
		}
	}
}

func TestSparkBasisPoints(t *testing.T) {
	nan := float32(math.NaN())
	got := sparkBasisPoints([]float32{10.1, nan, 9.9}, 10)
	if len(got) != 3 || got[0] != 100 || got[1] != nil || got[2] != -100 {
		t.Fatalf("万分比：%v", got)
	}
	if len(sparkBasisPoints(nil, 10)) != 0 || len(sparkBasisPoints([]float32{1}, 0)) != 0 {
		t.Fatal("没有数据返回空数组")
	}
}

// ---- 接口 ----

type fakeCloudScan struct{}

func (fakeCloudScan) ListPage(start, count uint16) ([]tdx.ListQuote, error) {
	if start > 0 {
		return nil, nil
	}
	return []tdx.ListQuote{
		{Market: tdx.MarketSH, Code: "601398", Price: 7.7, PreClose: 7, High: 7.7, Low: 7, Amount: 10e8},
		{Market: tdx.MarketSH, Code: "600036", Price: 39, PreClose: 40, High: 40, Low: 38.8, Amount: 20e8},
		{Market: tdx.MarketSH, Code: "688981", Price: 100, PreClose: 100, High: 101, Low: 99, Amount: 30e8},
		{Market: tdx.MarketSZ, Code: "300750", Price: 210, PreClose: 200, High: 212, Low: 199, Amount: 40e8},
	}, nil
}

// 普通回填不含除权，日线收盘必须和模拟行情的昨收一致。
func cloudPreviousBar(t *testing.T, code, day string) ds.StockBar {
	t.Helper()
	quotes, _ := fakeCloudScan{}.ListPage(0, 100)
	for _, q := range quotes {
		if q.Code == code {
			return ds.StockBar{Date: day, Close: q.PreClose, Mult: 1}
		}
	}
	t.Fatalf("缺少模拟行情 %s", code)
	return ds.StockBar{}
}

func (fakeCloudScan) IndustryBoards() ([]tdx.BoardQuote, error) {
	return []tdx.BoardQuote{{Code: "881386", Name: "全国性银行", Price: 1010, PreClose: 1000}}, nil
}
func (fakeCloudScan) IndustryL1Boards() ([]tdx.BoardQuote, error) {
	return []tdx.BoardQuote{{Code: "881385", Name: "银行", Price: 990, PreClose: 1000}}, nil
}
func (fakeCloudScan) Close() error { return nil }

type failedCloudScan struct{ fakeCloudScan }

func (failedCloudScan) ListPage(uint16, uint16) ([]tdx.ListQuote, error) {
	return nil, errors.New("模拟超时")
}

func TestMarketCloudFirstFailureAndRecovery(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	// 用确定的盘中时刻，不能把重启前的价格当成现价。
	srv.now = func() time.Time { return time.Date(2026, 12, 25, 10, 0, 0, 0, ds.Shanghai) }
	ctx := t.Context()
	srv.home.loopOnce.Do(func() {})
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	srv.home.quotes = func(context.Context, []keyedQuote, time.Time) (map[string]LiveQuote, error) { return nil, nil }
	noFetch := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(noFetch, noFetch)
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return failedCloudScan{} })
	srv.home.market.ScanNow(ctx)
	cookies := testAdminCookies(t, h)
	status := srv.home.market.Status()
	reason := "行情读取失败，上次尝试 " + status.LastTry.In(ds.Shanghai).Format("01-02 15:04:05") +
		"，预计 " + status.NextRetry.In(ds.Shanghai).Format("01-02 15:04:05") + " 重试"
	for _, path := range []string{"/api/home/market", "/api/market/cloud", "/api/market/cloud?top=12"} {
		resp := getJSON(t, h, cookies, path).(map[string]any)
		if !strings.HasPrefix(resp["reason"].(string), reason) || resp["asOf"] != nil || resp["detail"] != nil {
			t.Fatalf("首次失败 %s：%v", path, resp)
		}
	}
	seedCloudBoards(t, st, time.Now())
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.ScanNow(ctx)
	fresh := getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	srv.home.market = job.NewHomeMarket(st)
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	m := getJSON(t, h, cookies, "/api/home/market").(map[string]any)
	for _, path := range []string{"/api/market/cloud", "/api/market/cloud?top=12"} {
		cloud := getJSON(t, h, cookies, path).(map[string]any)
		if cloud["restored"] != true || cloud["available"] != true || cloud["asOf"] != fresh["asOf"] || m["asOf"] != cloud["asOf"] || m["snapshotLabel"] != cloud["snapshotLabel"] || m["stale"] != true || !strings.Contains(cloud["staleReason"].(string), "非实时行情") {
			t.Fatalf("市场带、云图的快照标记不一致：%s", path)
		}
	}
	if m["breadth"].(map[string]any)["up"] != fresh["summary"].(map[string]any)["up"] || m["amount"].(map[string]any)["today"] != float64(100e8) || m["ranks"].(map[string]any)["fall"].([]any)[0].(map[string]any)["code"] != "600036" {
		t.Fatal("市场带与涨跌榜必须来自同一轮")
	}
	if srv.home.market.Status().Snapshot != nil {
		t.Fatal("请求展示接口不能让旧行情进入业务读取路径")
	}
}

func TestMarketCloudEndpoints(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cloud.db"), store.Open)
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
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true }) // 不起后台扫描循环，下面手动扫
	// 指数名单不联网：沪深300 已有名单，中证A500 最近一次失败（1 小时内不重试）。
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	ctx := t.Context()
	now := time.Now()
	if err := st.ReplaceIndexMembers(ctx, "000300", "csindex", []string{"601398", "600036"}, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordIndexMemberFailure(ctx, "000510", "中证官网：超时；东财数据中心：超时", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookies := testAdminCookies(t, h)

	// 还没扫：不给空图冒充，写清原因。
	resp := getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	if resp["available"] != false || !strings.Contains(resp["reason"].(string), "正在扫描") {
		t.Fatalf("没扫完：%v", resp)
	}
	// 开盘前重启：扫过了但全是零成交，写等 9:25，不写“约 1 分钟”。
	if got := noSnapshotReason(job.HomeMarketStatus{NoTrades: true}, "画出云图"); got != "今天还没有成交，集合竞价撮合（9:25）后画出云图" {
		t.Fatalf("开盘前：%s", got)
	}
	attempt := time.Date(2026, 12, 25, 2, 8, 15, 0, time.UTC)
	if got := noSnapshotReason(job.HomeMarketStatus{Scanning: true, LastError: "x", LastTry: attempt}, "画出云图"); !strings.Contains(got, "正在重新读取") {
		t.Fatalf("重试中不要提示过去的时间：%s", got)
	}
	if got := noSnapshotReason(job.HomeMarketStatus{NoTrades: true, LastError: "x", LastTry: attempt}, "画出云图"); !strings.Contains(got, "行情读取失败，上次尝试 12-25 10:08:15") {
		t.Fatalf("扫描失败优先说失败：%s", got)
	}
	srv.home.market.ScanNow(ctx)
	// 行业没同步：给出修复动作。
	resp = getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	if resp["available"] != false || resp["fix"] != "sync.boards" || resp["boards"].(map[string]any)["enabled"] != false || !strings.Contains(resp["reason"].(string), "没有启用板块同步") {
		t.Fatalf("缺行业分类：%v", resp)
	}
	srv.opt.Boards = job.NewTDXBoardSyncer(st) // 启用了板块同步、还没开始：写大约要多久，页面据此给“立即同步”
	resp = getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	if b := resp["boards"].(map[string]any); b["enabled"] != true || b["running"] != false || !strings.Contains(resp["reason"].(string), "同步大约要") {
		t.Fatalf("还没同步过：%v", resp)
	}
	srv.opt.Boards = nil
	seedCloudBoards(t, st, now)
	if err := st.SaveNames(ctx, map[string]string{"601398": "工商银行", "600036": "招商银行", "688981": "中芯国际", "300750": "宁德时代"}, now); err != nil {
		t.Fatal(err)
	}

	resp = getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	if resp["available"] != true || resp["scope"] != "all" || resp["size"] != "mv" {
		t.Fatalf("全图：%v", resp)
	}
	counts := resp["counts"].(map[string]any)
	if counts["l1"] != 3.0 || counts["l2"] != 3.0 || counts["stocks"] != 4.0 {
		t.Fatalf("层级计数：%v", counts)
	}
	if f, _ := resp["fields"].([]any); len(f) != 9 || f[0] != "code" || f[7] != "amp" || f[8] != "sharesPending" {
		t.Fatalf("字段说明：%v", resp["fields"])
	}
	var bank map[string]any
	for _, g := range resp["groups"].([]any) {
		if g.(map[string]any)["code"] == "881385" {
			bank = g.(map[string]any)
		}
	}
	if bank == nil || bank["name"] != "银行" || bank["est"] != false || math.Abs(bank["pct"].(float64)+0.01) > 1e-9 {
		t.Fatalf("一级银行用类型 7 行情：%v", bank)
	}
	child := bank["children"].([]any)[0].(map[string]any)
	if child["code"] != "881386" || child["est"] != false || len(child["stocks"].([]any)) != 2 {
		t.Fatalf("二级全国性银行：%v", child)
	}
	row := child["stocks"].([]any)[0].([]any)
	if len(row) != len(cloudFields) || row[1] == "" {
		t.Fatalf("个股数组带名称：%v", row)
	}
	summary := resp["summary"].(map[string]any)
	if summary["up"] != 2.0 || summary["down"] != 1.0 || summary["flat"] != 1.0 {
		t.Fatalf("范围汇总：%v", summary)
	}
	// v4 P18（复评 P2-5）：首页小图 top=N 只给每个二级行业面积最大的前 N 只、少两列；行业汇总仍是全部成分的。
	topResp := getJSON(t, h, cookies, "/api/market/cloud?scope=all&size=mv&top=1").(map[string]any)
	if f, _ := topResp["fields"].([]any); len(f) != len(cloudTopFields) || f[0] != "code" || f[5] != "mv" || topResp["top"] != 1.0 {
		t.Fatalf("top 字段：%v %v", topResp["fields"], topResp["top"])
	}
	for _, g := range topResp["groups"].([]any) {
		if g.(map[string]any)["code"] != "881385" {
			continue
		}
		tc := g.(map[string]any)["children"].([]any)[0].(map[string]any)
		rows := tc["stocks"].([]any)
		if len(rows) != 1 || tc["count"] != 2.0 || len(rows[0].([]any)) != len(cloudTopFields) || rows[0].([]any)[0] != row[0] {
			t.Fatalf("top=1 二级行业：%v", tc)
		}
	}
	if w := do(h, http.MethodGet, "/api/market/cloud?top=0", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("top=0 应拒绝：%d", w.Code)
	}
	// 全图不受 top 请求的影响（两份分开缓存）
	if again := getJSON(t, h, cookies, "/api/market/cloud").(map[string]any); len(again["fields"].([]any)) != len(cloudFields) {
		t.Fatalf("全图字段：%v", again["fields"])
	}
	if _, ok := summary["amountCompare"]; !ok {
		t.Fatal("全图给出较昨日同时（沪深两市）")
	}
	scopes := resp["scopes"].([]any)
	if len(scopes) != len(cloudScopes) {
		t.Fatalf("左栏范围：%v", scopes)
	}
	for _, sc := range scopes {
		v := sc.(map[string]any)
		switch v["key"] {
		case "hs300":
			if v["available"] != true || v["count"] != 2.0 || v["source"] != "csindex" {
				t.Fatalf("沪深300：%v", v)
			}
		case "a500":
			if v["available"] != false || !strings.Contains(v["reason"].(string), "暂时取不到") {
				t.Fatalf("中证A500 取不到要写原因、不给近似名单：%v", v)
			}
		case "cyb":
			if v["count"] != 1.0 {
				t.Fatalf("创业板：%v", v)
			}
		}
	}

	// 同一轮快照第二次请求走缓存；接受 gzip 时直接给预压缩字节。
	r := httptest.NewRequest("GET", "http://localhost/api/market/cloud", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("Accept-Encoding", "gzip")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip：%d %v", w.Code, w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	var gz map[string]any
	if err := json.Unmarshal(plain, &gz); err != nil || gz["available"] != true {
		t.Fatalf("gzip 内容：%v %v", err, gz["available"])
	}

	resp = getJSON(t, h, cookies, "/api/market/cloud?scope=hs300&size=float").(map[string]any)
	if resp["available"] != true || resp["counts"].(map[string]any)["stocks"] != 2.0 || resp["size"] != "float" {
		t.Fatalf("沪深300 范围：%v", resp)
	}
	if _, ok := resp["summary"].(map[string]any)["amountCompare"]; ok {
		t.Fatal("非全图范围不给较昨日同时")
	}
	resp = getJSON(t, h, cookies, "/api/market/cloud?scope=a500").(map[string]any)
	if resp["available"] != false || !strings.Contains(resp["reason"].(string), "其余范围照常") {
		t.Fatalf("中证A500 不可用：%v", resp)
	}
	resp = getJSON(t, h, cookies, "/api/market/cloud?scope=mine").(map[string]any)
	if resp["available"] != false || !strings.Contains(resp["reason"].(string), "自选") {
		t.Fatalf("没有自选：%v", resp)
	}
	if err := st.WatchStock(ctx, store.SecStock, "300750", now); err != nil {
		t.Fatal(err)
	}
	resp = getJSON(t, h, cookies, "/api/market/cloud?scope=mine&size=amount").(map[string]any)
	if resp["available"] != true || resp["counts"].(map[string]any)["stocks"] != 1.0 {
		t.Fatalf("自选范围：%v", resp)
	}
	// v7 W1：全图（以及任何非自选范围）的左栏里“自选与持仓”可用、有只数和涨跌；加了自选之后不沿用加之前缓存的整包。
	resp = getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)
	var mineView map[string]any
	for _, sc := range resp["scopes"].([]any) {
		if v := sc.(map[string]any); v["key"] == "mine" {
			mineView = v
		}
	}
	if mineView == nil || mineView["available"] != true || mineView["count"] != 1.0 {
		t.Fatalf("全图左栏的自选与持仓：%v", mineView)
	}
	if pct, _ := mineView["pct"].(float64); math.Abs(pct-0.05) > 1e-6 {
		t.Fatalf("全图左栏的自选与持仓要有涨跌：%v", mineView)
	}
	for _, bad := range []string{"/api/market/cloud?scope=hk", "/api/market/cloud?size=pe"} {
		if w := do(h, "GET", bad, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s：HTTP %d", bad, w.Code)
		}
	}

	// 浮窗：子行业成分 + 迷你分时（数组与成分一一对应）。
	sec := getJSON(t, h, cookies, "/api/market/cloud/sector?code=881386").(map[string]any)
	if sec["available"] != true || sec["name"] != "全国性银行" || sec["level"] != 2.0 || sec["up"] != 1.0 || sec["down"] != 1.0 {
		t.Fatalf("子行业：%v", sec)
	}
	if p := sec["parent"].(map[string]any); p["code"] != "881385" || p["name"] != "银行" {
		t.Fatalf("上一级：%v", p)
	}
	if len(sec["stocks"].([]any)) != 2 || len(sec["spark"].([]any)) != 2 {
		t.Fatalf("成分与分时一一对应：%v / %v", sec["stocks"], sec["spark"])
	}
	l1 := getJSON(t, h, cookies, "/api/market/cloud/sector?code=881385").(map[string]any)
	if l1["level"] != 1.0 || len(l1["stocks"].([]any)) != 2 {
		t.Fatalf("一级行业成分：%v", l1)
	}
	if w := do(h, "GET", "/api/market/cloud/sector?code=999999", "", cookies, ""); w.Code != http.StatusNotFound {
		t.Fatalf("未知行业：HTTP %d", w.Code)
	}
}

func seedCloudBoards(t *testing.T, st *store.Store, now time.Time) {
	t.Helper()
	ctx := context.Background()
	res := store.BoardSyncResult{
		Boards: []store.Board{
			{Code: "881385", Name: "银行", Kind: store.BoardIndustryL1},
			{Code: "881318", Name: "电子", Kind: store.BoardIndustryL1},
			{Code: "881260", Name: "电力设备", Kind: store.BoardIndustryL1},
			{Code: "881386", Name: "全国性银行", Kind: store.BoardIndustry},
			{Code: "881319", Name: "半导体", Kind: store.BoardIndustry},
			{Code: "881262", Name: "电池", Kind: store.BoardIndustry},
		},
		Members: map[string][]string{
			"881385": {"601398", "600036"}, "881318": {"688981"}, "881260": {"300750"},
			"881386": {"601398", "600036"}, "881319": {"688981"}, "881262": {"300750"},
		},
		SyncedBoards:  []string{"881385", "881318", "881260", "881386", "881319", "881262"},
		CompleteKinds: []string{store.BoardIndustryL1, store.BoardIndustry},
		UpdatedAt:     now.UnixMilli(),
	}
	if err := st.ReplaceBoardSync(ctx, res); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeriveIndustryParents(ctx); err != nil {
		t.Fatal(err)
	}
}

// 新装当天：名称和市值还没到时有人打开过云图，补算不改行情时间，之后再请求必须是补算后的结果。
func TestMarketCloudRefreshesAfterBackfill(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	ctx, now := t.Context(), time.Now()
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true }) // 不起后台扫描循环，下面手动扫
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	seedCloudBoards(t, st, now)
	srv.home.market.ScanNow(ctx)

	paths := []string{"/api/market/cloud", "/api/market/cloud?scope=all&size=mv&top=12", "/api/market/cloud?scope=sh&size=float"}
	// 返回行情时间、市值日期，以及云图里有名称、有总市值的股票数。
	read := func(path string) (asOf, capsDay string, named, withMV, noSize int) {
		t.Helper()
		resp := getJSON(t, h, cookies, path).(map[string]any)
		if resp["available"] != true {
			t.Fatalf("%s：%v", path, resp)
		}
		mvCol := slices.Index(resp["fields"].([]any), any("mv"))
		for _, g := range resp["groups"].([]any) {
			for _, c := range g.(map[string]any)["children"].([]any) {
				for _, row := range c.(map[string]any)["stocks"].([]any) {
					if cols := row.([]any); cols[1] != "" {
						named++
					}
					if mv, _ := row.([]any)[mvCol].(float64); mv > 0 {
						withMV++
					}
				}
			}
		}
		return resp["asOf"].(string), resp["capsDay"].(string), named, withMV, int(resp["summary"].(map[string]any)["noSize"].(float64))
	}
	want := map[string]int{paths[0]: 4, paths[1]: 4, paths[2]: 3}
	before := map[string]string{}
	for _, p := range paths {
		asOf, capsDay, named, withMV, noSize := read(p)
		if capsDay != "" || named != 0 || withMV != 0 || noSize != want[p] {
			t.Fatalf("%s 补算前：市值日期 %q，有名称 %d、有市值 %d、没有面积 %d", p, capsDay, named, withMV, noSize)
		}
		before[p] = asOf
	}
	sector := func() string {
		raw, _ := json.Marshal(getJSON(t, h, cookies, "/api/market/cloud/sector?code=881386"))
		return string(raw)
	}
	if s := sector(); strings.Contains(s, "工商银行") {
		t.Fatalf("补算前行业浮窗：%s", s)
	}

	// 休市时快照停在上一交易日，不能用自然日的“昨天”模拟昨收。
	day, err := st.PrevTradingDay(ctx, srv.home.market.Status().Snapshot.QuoteDay)
	if err != nil {
		t.Fatal(err)
	}
	mv := 1e12
	bars, ext := map[string][]ds.StockBar{}, map[string][]ds.StockExt{}
	for _, code := range []string{"601398", "600036", "688981", "300750"} {
		bars[code] = []ds.StockBar{cloudPreviousBar(t, code, day)}
		ext[code] = []ds.StockExt{{Date: day, TotalMV: &mv, FloatMV: &mv}}
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"fixture": bars}, ext); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"601398": "工商银行", "600036": "招商银行", "688981": "中芯国际", "300750": "宁德时代"}, now); err != nil {
		t.Fatal(err)
	}
	srv.home.market.FillNow(ctx)

	for _, p := range paths {
		asOf, capsDay, named, withMV, noSize := read(p)
		if asOf != before[p] {
			t.Fatalf("%s 补算不应改行情时间：%s → %s", p, before[p], asOf)
		}
		if capsDay != day || named != want[p] || withMV != want[p] || noSize != 0 {
			t.Errorf("%s 补算后：市值日期 %q，有名称 %d、有市值 %d、没有面积 %d", p, capsDay, named, withMV, noSize)
		}
	}
	if s := sector(); !strings.Contains(s, "工商银行") {
		t.Errorf("补算后行业浮窗应有名称：%s", s)
	}
	if resp := getJSON(t, h, cookies, paths[0]).(map[string]any); resp["capsFilling"] != false {
		t.Errorf("都有市值了，页面不用再取：%v", resp["capsFilling"])
	}
	cs := srv.cloudState()
	cs.mu.Lock()
	n := len(cs.payloads)
	cs.mu.Unlock()
	if n != len(paths) {
		t.Errorf("补算前的缓存应清掉，还有 %d 份", n)
	}
}

// 估值分批入库，补算赶在中途：每补一次，云图都要拿到新结果（市值日期没变，不能命中上一次的缓存）；
// 一直没有估值的股票不让页面没完没了地重取。
func TestMarketCloudFollowsPartialBackfill(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	ctx, now := t.Context(), time.Now()
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true }) // 不起后台扫描循环，下面手动扫
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	seedCloudBoards(t, st, now)
	if err := st.SaveNames(ctx, map[string]string{"601398": "工商银行", "600036": "招商银行", "688981": "中芯国际", "300750": "宁德时代"}, now); err != nil {
		t.Fatal(err)
	}
	srv.home.market.ScanNow(ctx)
	day, err := st.PrevTradingDay(ctx, srv.home.market.Status().Snapshot.QuoteDay)
	if err != nil {
		t.Fatal(err)
	}
	land := func(code string) {
		t.Helper()
		mv := 1e12
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"fixture": {code: {cloudPreviousBar(t, code, day)}}},
			map[string][]ds.StockExt{code: {{Date: day, TotalMV: &mv, FloatMV: &mv}}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string, noSize float64, filling bool) {
		t.Helper()
		for _, p := range []string{"/api/market/cloud", "/api/market/cloud?scope=all&size=mv&top=12"} {
			resp := getJSON(t, h, cookies, p).(map[string]any)
			if got := resp["summary"].(map[string]any)["noSize"]; got != noSize || resp["capsFilling"] != filling {
				t.Fatalf("%s %s：没有市值的 %v 只（应为 %v），还在补 %v（应为 %v）", step, p, got, noSize, resp["capsFilling"], filling)
			}
		}
	}
	land("601398")
	srv.home.market.FillNow(ctx)
	check("第一批", 3, true)
	land("600036")
	srv.home.market.FillNow(ctx)
	check("第二批", 2, true)
	land("688981")
	srv.home.market.FillNow(ctx)
	check("第三批", 1, true)
	srv.home.market.FillNow(ctx)
	check("没有再变多", 1, false)
}

// newCloudServer：行业分类与名称就绪、不联网、不起后台扫描的云图服务。
func newCloudServer(t *testing.T) (*Server, http.Handler, *store.Store, []*http.Cookie) {
	t.Helper()
	srv, h, st := newTestServerWithStore(t)
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	seedCloudBoards(t, st, time.Now())
	return srv, h, st, testAdminCookies(t, h)
}

// 同一轮快照过了零点：时段变了要给新结果（不能还是“已收盘”的缓存），并写明行情是哪天的。
func TestMarketCloudQuoteDayAfterMidnight(t *testing.T) {
	srv, h, _, cookies := newCloudServer(t)
	stocks := map[string]job.HomeStock{"601398": {Market: tdx.MarketSH, Price: 7.7, PreClose: 7, Amount: 10e8}}
	now := at("2026-12-24", 23, 50)
	srv.now = func() time.Time { return now }
	srv.home.market.SeedSnapshot(&job.HomeMarketSnapshot{AsOf: at("2026-12-24", 15, 6), Day: "2026-12-24", QuoteDay: "2026-12-24", Stocks: stocks})
	check := func(step, phase string) {
		t.Helper()
		if resp := getJSON(t, h, cookies, "/api/market/cloud").(map[string]any); resp["phase"] != phase || resp["quoteDay"] != "2026-12-24" {
			t.Errorf("%s：时段 %v、行情日 %v，应为 %s、2026-12-24", step, resp["phase"], resp["quoteDay"], phase)
		}
	}
	check("零点前", "closed")
	now = at("2026-12-25", 2, 7)
	check("过了零点", "offhours")
	srv.home.market.SeedSnapshot(&job.HomeMarketSnapshot{AsOf: at("2026-12-25", 1, 59), Day: "2026-12-25", QuoteDay: "2026-12-24", Stocks: stocks})
	check("零点后重启补扫", "offhours")
}

// 初始化暂停着也算“市值还会补上”：点“继续”以后，暂停时打开的页面才会接着来取。
func TestMarketCloudCapsFillingWhilePaused(t *testing.T) {
	srv, h, _, cookies := newCloudServer(t)
	ctx := t.Context()
	srv.home.market.ScanNow(ctx)
	for range 2 {
		srv.home.market.FillNow(ctx) // 本地没有估值：不会自己再变多
	}
	filling := func() any { return getJSON(t, h, cookies, "/api/market/cloud").(map[string]any)["capsFilling"] }
	if got := filling(); got != false {
		t.Fatalf("没有初始化在补：%v", got)
	}
	in := job.NewInitializer(srv.runner)
	srv.opt.Init = in
	in.Start(ctx, "测试")
	if got := filling(); got != true {
		t.Fatalf("初始化进行中：%v", got)
	}
	in.Pause(ctx)
	if got := filling(); got != true {
		t.Fatalf("初始化暂停：%v，应为 true", got)
	}
}

func TestCloudRowSharesPending(t *testing.T) {
	stocks := map[string]job.HomeStock{"600000": {Price: 5, PreClose: 5, Amount: 1000}, "600001": {Price: 5, PreClose: 5, Amount: 1000}}
	job.ApplyIntradayCaps(stocks, map[string]store.MarketCapBase{"600000": {PrevClose: 10, Close: 10, TotalMV: 1000}})
	i := slices.Index(cloudFields, "sharesPending")
	if i < 0 {
		t.Fatal("缺少股本待核标志")
	}
	if cloudStockRow("600000", "", stocks["600000"])[i] != 1 || cloudStockRow("600001", "", stocks["600001"])[i] == 1 {
		t.Fatal("缺估值与股本待核混淆")
	}
}
