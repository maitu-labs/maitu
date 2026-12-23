package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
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

var errTDXFail = errors.New("连接被拒")

// fakeTDXClient 是 web REST 测试用的假 TDX 监控客户端（不真连网络）。
type fakeTDXClient struct {
	flow    tdx.CapitalFlow
	flowErr error
	unusual []tdx.Unusual
	top     tdx.TopBoard
	topErr  error
}

func (f *fakeTDXClient) CapitalFlow(code string) (tdx.CapitalFlow, error) { return f.flow, f.flowErr }
func (f *fakeTDXClient) Unusual(market uint8, start, count uint32) ([]tdx.Unusual, error) {
	if int(start) >= len(f.unusual) {
		return nil, nil
	}
	end := min(int(start)+int(count), len(f.unusual))
	return f.unusual[start:end], nil
}
func (f *fakeTDXClient) TopBoard(size uint8) (tdx.TopBoard, error) { return f.top, f.topErr }
func (f *fakeTDXClient) Close() error                              { return nil }

func newTDXTestServer(t *testing.T, f tdx.MonitorClient) (http.Handler, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "tdx.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mon := job.NewTDXMonitor(st)
	mon.SetNewClient(func() (tdx.MonitorClient, error) { return f, nil })
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	h := New(Options{PasswordHash: string(hash), TDXMonitor: mon}, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler()
	t.Cleanup(func() { mon.Close(); st.Close() })
	return h, st
}

func TestTDXRoutesRequireAuth(t *testing.T) {
	h, _ := newTDXTestServer(t, &fakeTDXClient{})
	for _, path := range []string{"/api/tdx/capital-flow?code=600519", "/api/tdx/unusual", "/api/tdx/top-board?type=rise"} {
		if w := do(h, "GET", path, "", nil, ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s 未登录应 401：%d", path, w.Code)
		}
	}
}

func TestTDXCapitalFlowREST(t *testing.T) {
	f := &fakeTDXClient{flow: tdx.CapitalFlow{TodayMainNetIn: 1000, FiveDaySuperNet: 500}}
	h, st := newTDXTestServer(t, f)
	cookies := testAdminCookies(t, h)
	// 非法 code → 400。
	if w := do(h, "GET", "/api/tdx/capital-flow?code=abc", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 code 应 400：%d", w.Code)
	}
	if w := do(h, "GET", "/api/tdx/capital-flow?code=512480", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("ETF code 应 400（仅个股）：%d", w.Code)
	}
	w := do(h, "GET", "/api/tdx/capital-flow?code=600519", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("资金流应 200：%d %s", w.Code, w.Body)
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["available"] != true || resp["source"] != "tdx-mac" || resp["cached"] != false {
		t.Fatalf("首次应 available:true source:tdx-mac cached:false：%v", resp)
	}
	flow, _ := resp["flow"].(map[string]any)
	if flow["todayMainNetIn"] != float64(1000) || flow["fiveDaySuperNet"] != float64(500) {
		t.Fatalf("资金流字段错误：%v", flow)
	}
	if resp["asOf"] == nil || resp["asOf"] == float64(0) {
		t.Fatalf("应带 asOf：%v", resp)
	}
	// 第二次缓存命中。
	w2 := do(h, "GET", "/api/tdx/capital-flow?code=600519", "", cookies, "")
	var resp2 map[string]any
	json.Unmarshal(w2.Body.Bytes(), &resp2)
	if resp2["cached"] != true {
		t.Fatalf("第二次应 cached:true：%v", resp2)
	}
	_ = st
}

func TestTDXCapitalFlowFailureReturns200(t *testing.T) {
	f := &fakeTDXClient{flowErr: errTDXFail}
	h, _ := newTDXTestServer(t, f)
	cookies := testAdminCookies(t, h)
	w := do(h, "GET", "/api/tdx/capital-flow?code=600519", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("失败应 HTTP 200：%d", w.Code)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["available"] != false || resp["reason"] == "" || resp["reason"] == nil {
		t.Fatalf("失败应 available:false 带 reason：%v", resp)
	}
}

func TestTDXUnusualREST(t *testing.T) {
	f := &fakeTDXClient{unusual: []tdx.Unusual{{Code: "600519", Market: tdx.MarketSH, Time: "10:00:00", Desc: "封涨停板", Value: "1800.00/100", Type: 20}}}
	h, st := newTDXTestServer(t, f)
	if err := st.SaveNames(t.Context(), map[string]string{"600519": "贵州茅台"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	w := do(h, "GET", "/api/tdx/unusual?limit=50", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("异动应 200：%d %s", w.Code, w.Body)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["available"] != true || resp["source"] != "tdx-quote" {
		t.Fatalf("异动响应错误：%v", resp)
	}
	items, _ := resp["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("应有异动条目：%v", resp)
	}
	item, _ := items[0].(map[string]any)
	if item["code"] != "600519" || item["name"] != "贵州茅台" || item["desc"] != "封涨停板" || item["time"] != "10:00:00" {
		t.Fatalf("异动条目字段错误（名称应解析）：%v", item)
	}
	// V2：白话描述、方向与采集状态字段。
	if item["text"] != "1800.00 元封涨停，封单 100 手" || item["dir"] != float64(1) || item["market"] != "sh" {
		t.Fatalf("异动条目应带白话描述与方向：%v", item)
	}
	if resp["warming"] != false || resp["stale"] != false || resp["day"] == "" || resp["asOf"] == float64(0) {
		t.Fatalf("首次读取应等到首轮采集完成：%v", resp)
	}
}

// V2：mine=1 时自选与持仓相关的异动排在前面并标 mine；mineOnly=1 只返回相关的。
func TestTDXUnusualRESTMineFirst(t *testing.T) {
	f := &fakeTDXClient{unusual: []tdx.Unusual{
		{Code: "000001", Market: tdx.MarketSZ, Time: "09:31:00", Desc: "急速拉升", Value: "1.58%", Type: 0x1d},
		{Code: "600519", Market: tdx.MarketSH, Time: "10:00:00", Desc: "封涨停板", Value: "1800.00/100", Type: 20},
		{Code: "300750", Market: tdx.MarketSZ, Time: "10:05:00", Desc: "急速下跌", Value: "-1.56%", Type: 0x1e},
	}}
	h, st := newTDXTestServer(t, f)
	if err := st.WatchStock(t.Context(), store.SecStock, "000001", time.Now()); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	w := do(h, "GET", "/api/tdx/unusual?limit=4&mine=1", "", cookies, "")
	var resp struct {
		Available bool             `json:"available"`
		MineCount int              `json:"mineCount"`
		Items     []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Available || resp.MineCount != 1 || len(resp.Items) != 4 {
		t.Fatalf("mine=1 应返回 4 条：%s", w.Body)
	}
	// 假客户端两市返回同一列表：相关的 000001 两条在前（最多占一半），其余按时间倒序。
	if resp.Items[0]["code"] != "000001" || resp.Items[0]["mine"] != true || resp.Items[1]["code"] != "000001" {
		t.Fatalf("自选相关应排在前面：%v", resp.Items)
	}
	if resp.Items[2]["code"] != "300750" || resp.Items[2]["mine"] != false {
		t.Fatalf("其余应按时间倒序：%v", resp.Items)
	}
	w = do(h, "GET", "/api/tdx/unusual?limit=10&mineOnly=1", "", cookies, "")
	resp.Items = nil
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("mineOnly 只应返回相关的 2 条：%v", resp.Items)
	}
	for _, it := range resp.Items {
		if it["code"] != "000001" {
			t.Fatalf("mineOnly 不应混入无关条目：%v", resp.Items)
		}
	}
}

func TestTDXTopBoardREST(t *testing.T) {
	f := &fakeTDXClient{top: tdx.TopBoard{
		Increase: []tdx.TopBoardItem{{Code: "600519", Market: tdx.MarketSH, Price: 1800, Value: 10}},
		Decrease: []tdx.TopBoardItem{{Code: "000001", Market: tdx.MarketSZ, Price: 10, Value: -5}},
	}}
	h, _ := newTDXTestServer(t, f)
	cookies := testAdminCookies(t, h)
	// 非法 type → 400。
	if w := do(h, "GET", "/api/tdx/top-board?type=bogus", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 type 应 400：%d", w.Code)
	}
	if w := do(h, "GET", "/api/tdx/top-board", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("缺 type 应 400：%d", w.Code)
	}
	w := do(h, "GET", "/api/tdx/top-board?type=rise&limit=20", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("排行应 200：%d %s", w.Code, w.Body)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["type"] != "rise" || resp["source"] != "tdx-quote" {
		t.Fatalf("排行响应错误：%v", resp)
	}
	items, _ := resp["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("涨幅榜应 1 条：%v", resp)
	}
	item, _ := items[0].(map[string]any)
	if item["code"] != "600519" || item["market"] != "sh" || item["value"] != float64(10) {
		t.Fatalf("排行条目字段错误：%v", item)
	}
	// fall 共享缓存。
	w2 := do(h, "GET", "/api/tdx/top-board?type=fall", "", cookies, "")
	var resp2 map[string]any
	json.Unmarshal(w2.Body.Bytes(), &resp2)
	items2, _ := resp2["items"].([]any)
	if len(items2) != 1 || items2[0].(map[string]any)["code"] != "000001" {
		t.Fatalf("跌幅榜映射错误：%v", resp2)
	}
}

func TestTDXMonitorNilReturnsUnavailable(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "tdx-nil.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, _ := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	h := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler()
	cookies := testAdminCookies(t, h)
	w := do(h, "GET", "/api/tdx/capital-flow?code=600519", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("监控未启用应 200：%d", w.Code)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["available"] != false {
		t.Fatalf("监控未启用应 available:false：%v", resp)
	}
}
