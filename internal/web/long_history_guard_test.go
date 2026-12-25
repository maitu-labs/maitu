package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// 守护测试：长历史还没就绪时，把用到多年历史的入口跑一遍，没有一个给出数字；每个都说明“历史还在补”。
// 库里特意放了够算“近 5 年分位”的样本（70 天估值），就绪之后同样的请求有数——说明没就绪时的空不是因为没数据。
// 新增一个用到长历史的接口时，把它加进这张表。
func TestLongHistoryGuardNoNumbersWhilePending(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	ctx := t.Context()
	var bars []ds.StockBar
	var ext []ds.StockExt
	day := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
	for len(bars) < 70 {
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			pe := 10 + float64(len(bars)%7)
			d := day.Format(time.DateOnly)
			bars = append(bars, ds.StockBar{Date: d, Close: 10, Mult: 1})
			ext = append(ext, ds.StockExt{Date: d, Open: 10, High: 10, Low: 10, Volume: 1000, Amount: 1e8, PETTM: &pe, PB: &pe})
		}
		day = day.AddDate(0, 0, 1)
	}
	last := bars[len(bars)-1].Date
	lastDay, _ := time.Parse(time.DateOnly, last)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"fixture": {"600001": bars}}, map[string][]ds.StockExt{"600001": ext}); err != nil {
		t.Fatal(err)
	}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	call := func(method, path, body string) (int, string) {
		w := do(h, method, path, body, cookies, "")
		return w.Code, w.Body.String()
	}
	screenerPct := func() any {
		t.Helper()
		code, body := call(http.MethodGet, "/api/screener?limit=5&refresh=1", "")
		var out struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusOK || len(out.Items) != 1 {
			t.Fatalf("普通筛选：%d %s", code, body)
		}
		return out.Items[0]["pePct5Y"]
	}
	// 就绪时（没写过记录）：有数。这是对照，证明夹具里的数据够算。
	if v := screenerPct(); v == nil {
		t.Fatal("对照失败：就绪时这只股票应该有近 5 年 PE 分位")
	}
	if v, err := st.StockPEPercentile(ctx, "600001", lastDay); err != nil || v == nil {
		t.Fatalf("对照失败：就绪时告警用的 PE 分位应有值：%v %v", v, err)
	}

	if err := st.MarkLongHistoryPending(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	const why = "历史还在补"
	mf := `{"from":"2020-01-01","to":"` + last + `","topN":3,"weights":{"momentum":100}}`
	// 一、网页接口：要么不是 200，要么明确标了“不足 / 历史不足”，并且都带原因。
	for _, c := range []struct {
		name, method, path, body string
		ok                       func(code int, body string) bool
	}{
		{"选股：历史截面", http.MethodGet, "/api/screener?limit=5&asOf=" + last, "", func(code int, _ string) bool { return code == http.StatusConflict }},
		{"选股：近 5 年分位条件", http.MethodGet, "/api/screener?limit=5&pePctMax=50", "", func(code int, body string) bool {
			return code == http.StatusOK && strings.Contains(body, `"historyLacking"`) && strings.Contains(body, `"total":0`)
		}},
		{"选股：近 5 年 PB 分位条件", http.MethodGet, "/api/screener?limit=5&pbPctMax=50", "", func(code int, body string) bool {
			return code == http.StatusOK && strings.Contains(body, `"historyLacking"`)
		}},
		{"因子研究", http.MethodGet, "/api/screener/factor-research", "", func(code int, body string) bool {
			return code == http.StatusOK && strings.Contains(body, `"sufficient":false`) && strings.Contains(body, `"factors":[]`)
		}},
		{"多因子回测", http.MethodPost, "/api/multifactor/backtest", mf, func(code int, _ string) bool { return code >= 400 }},
		{"温度计回测（参数用到市场广度）", http.MethodPost, "/api/backtest", `{}`, func(code int, _ string) bool { return code == http.StatusConflict }},
		{"温度计稳健性", http.MethodPost, "/api/backtest/robust", `{}`, func(code int, _ string) bool { return code >= 400 }},
		{"温度计消融", http.MethodPost, "/api/backtest/ablation", `{}`, func(code int, _ string) bool { return code == http.StatusConflict }},
		{"温度实验室", http.MethodPost, "/api/backtest/temperature-lab", `{}`, func(code int, _ string) bool { return code == http.StatusConflict }},
	} {
		code, body := call(c.method, c.path, c.body)
		if !c.ok(code, body) || !strings.Contains(body, why) {
			t.Errorf("%s：没就绪时不该给数，并且要说明“%s”：%d %s", c.name, why, code, truncate(body, 300))
		}
	}
	// 模型体检：这份夹具里没有指数数据，走的是更早的“数据不足”分支；有指数数据时由 LoadDaysHistory 返回 409。
	// 两种都不给数。
	if code, body := call(http.MethodGet, "/api/model/health", ""); code != http.StatusConflict && !strings.Contains(body, `"sufficient":false`) {
		t.Errorf("模型体检：没就绪时不该给数：%d %s", code, truncate(body, 300))
	}
	// 二、普通筛选照常，但近 5 年分位这一列一律为空。
	if v := screenerPct(); v != nil {
		t.Errorf("没就绪时近 5 年 PE 分位应为空：%v", v)
	}
	// 三、取数层：告警用的分位是空值（不触发、不认领），不是错误。
	if v, err := st.StockPEPercentile(ctx, "600001", lastDay); err != nil || v != nil {
		t.Errorf("没就绪时告警用的 PE 分位应为空值：%v %v", v, err)
	}
	if err := st.RequireLongHistory(ctx); !store.IsHistoryPending(err) {
		t.Errorf("RequireLongHistory：%v", err)
	}
	if _, _, err := st.BuildScreenerSnapshotAt(ctx, last); !store.IsHistoryPending(err) {
		t.Errorf("历史截面快照：%v", err)
	}
	if _, err := st.FactorResearchMonthly(ctx, "", ""); !store.IsHistoryPending(err) {
		t.Errorf("因子研究取数：%v", err)
	}
	if err := job.BreadthHistoryPending(ctx, st, engine.DefaultParams()); !job.IsHistoryPending(err) {
		t.Errorf("用到广度的温度历史：%v", err)
	}
	noBreadth := engine.DefaultParams()
	noBreadth.Weights[2] = 0
	if err := job.BreadthHistoryPending(ctx, st, noBreadth); err != nil {
		t.Errorf("不用广度的参数不受影响：%v", err)
	}
	// 四、AI / MCP 工具：原话告诉用户在补历史，不能回答“没有符合条件的”。
	b := aiToolBackend{s: srv}
	fifty := 50.0
	for name, run := range map[string]func() (any, error){
		"query_screener 分位条件":  func() (any, error) { return b.QueryScreener(ctx, tools.ScreenerQuery{PEPctMax: &fifty, Limit: 10}) },
		"query_screener 按分位排序": func() (any, error) { return b.QueryScreener(ctx, tools.ScreenerQuery{Sort: "pePct", Limit: 10}) },
		"多因子试算": func() (any, error) {
			return b.MultiFactorPreview(ctx, backtest.MultiFactorSpec{From: "2020-01-01", To: last, TopN: 3, Weights: map[string]float64{"momentum": 100}})
		},
	} {
		out, err := run()
		var ue *tools.UserError
		if out != nil || !asUserError(err, &ue) || !strings.Contains(ue.Msg, why) {
			t.Errorf("AI 工具 %s：应返回说明“%s”的 UserError，不能有结果：%v %v", name, why, out, err)
		}
	}

	// 就绪之后（基金按“不同步基金”处理）：同样的请求恢复有数。
	if ready, err := st.SettleLongHistory(ctx, false); err != nil || !ready {
		t.Fatalf("就绪：%v %v", ready, err)
	}
	if v := screenerPct(); v == nil {
		t.Error("就绪后近 5 年 PE 分位应恢复")
	}
	if v, err := st.StockPEPercentile(ctx, "600001", lastDay); err != nil || v == nil {
		t.Errorf("就绪后告警用的 PE 分位应恢复：%v %v", v, err)
	}
	if code, body := call(http.MethodGet, "/api/screener?limit=5&asOf="+last, ""); code != http.StatusOK {
		t.Errorf("就绪后的历史截面：%d %s", code, truncate(body, 200))
	}
	if out, err := b.QueryScreener(ctx, tools.ScreenerQuery{PEPctMax: &fifty, Limit: 10}); err != nil || out == nil {
		t.Errorf("就绪后 AI 工具的分位条件：%v %v", out, err)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return fmt.Sprintf("%s…（共 %d 字节）", s[:n], len(s))
}

func asUserError(err error, target **tools.UserError) bool {
	ue, ok := err.(*tools.UserError)
	if ok {
		*target = ue
	}
	return ok
}
