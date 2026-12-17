package web

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// seedUSBreakout 写一只美股 301 根日线（截至最近一个已定稿开市日，看盘页不会再向插件补），
// 第 100 根起 1 拆 4（不复权价除以 4，记一条拆股），用来核对前复权与美元口径。
func seedUSBreakout(t *testing.T, srv *Server, st *store.Store, sym, typ string) string {
	t.Helper()
	ctx := t.Context()
	final, _ := time.Parse(time.DateOnly, market.USMeta.LatestFinalDate(srv.now()))
	lastOpen := srv.usPrevOpenDay(ctx, final.AddDate(0, 0, 1).Format(time.DateOnly))
	end, _ := time.Parse(time.DateOnly, lastOpen)
	raw := breakoutRaw(end)
	rows := make([]store.IntlBar, 0, len(raw))
	for i, d := range raw {
		k := 20.0 // 价格放大到美股的量级（约 200 美元）
		if i >= 100 {
			k = 5 // 1 拆 4 之后
		}
		rows = append(rows, store.IntlBar{Date: d.Date, Open: d.Open * k, High: d.High * k, Low: d.Low * k, Close: d.Close * k, Volume: d.Volume})
	}
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, sym, "test", rows); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertIntlActions(ctx, job.USMarketID, sym, "test", []store.IntlAction{{ExDate: raw[100].Date, SplitRatio: 4}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: sym, NameCN: "测试" + sym, Type: typ}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return lastOpen
}

type usReadbarResp struct {
	Code     string           `json:"code"`
	Kind     string           `json:"kind"`
	Market   string           `json:"market"`
	Currency string           `json:"currency"`
	Tradable bool             `json:"tradable"`
	AsOf     string           `json:"asOf"`
	Reading  *readbar.Reading `json:"reading"`
	Facts    []facts.Fact     `json:"facts"`
	Lines    []string         `json:"lines"`
	Risk     *readbar.RiskMap `json:"risk"`
	Plan     planDecision     `json:"plan"`
	Status   string           `json:"scoreStatus"`
	Text     string           `json:"scoreStatusText"`
}

func TestUSReadbarEndpoint(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)

	// 没装美股插件：404，不给任何读盘。
	if w := do(h, http.MethodGet, "/api/securities/us/NVDA/readbar", "", cookies, ""); w.Code != http.StatusNotFound {
		t.Fatalf("没装插件应 404：%d %s", w.Code, w.Body)
	}
	mountFakeUS(t, webFakeUS{})
	last := seedUSBreakout(t, srv, st, "NVDA", "stock")
	seedUSBreakout(t, srv, st, "SPX", "index")

	w := do(h, http.MethodGet, "/api/securities/us/nvda/readbar", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("readbar = %d %s", w.Code, w.Body)
	}
	var out usReadbarResp
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Code != "NVDA" || out.Kind != "us" || out.Market != "US" || out.Currency != "USD" || !out.Tradable || out.AsOf != last || out.Reading == nil {
		t.Fatalf("readbar = %+v", out)
	}
	// 前复权：最后一根等于真实价格；拆股日不是 −75% 的跳空。
	c := out.Reading.Candle
	if c.ChangePct == nil || math.Abs(*c.ChangePct) > 20 || c.LimitUp || c.LimitDown || c.OneWord {
		t.Fatalf("candle = %+v", c)
	}
	joined := strings.Join(out.Lines, "")
	if !strings.Contains(joined, "美元") || strings.Contains(strings.ReplaceAll(joined, "美元", ""), "元") {
		t.Fatalf("美股读盘应写美元：%q", out.Lines)
	}
	for _, f := range out.Facts {
		if f.Unit == facts.UnitYuan {
			t.Fatalf("美股事实不应是人民币：%+v", f)
		}
	}
	// 规则句过引用核对器：“213.4 美元[F3]”这类数字都能对上。
	p := &facts.Pack{Kind: "readbar", Facts: out.Facts}
	assertRuleClean(t, "us readbar", strings.Join(out.Lines, "\n"), p)

	// 风险地图：1 股起买（不是 100 的倍数也可以）、没有涨跌停、按美股账户（默认 1 万美元）算。
	r := out.Risk
	if r == nil || r.LimitUp != 0 || r.LimitDown != 0 || r.StopBelowLimit || r.Target2AboveLimit || r.Settings.Account != 10000 || r.Shares <= 0 {
		t.Fatalf("risk = %+v", r)
	}
	if byRisk := int(math.Floor(10000 * 0.01 / r.Risk)); r.Shares != min(byRisk, int(math.Floor(10000/r.Entry))) {
		t.Fatalf("美股仓位应按 1 股取整：%+v", r)
	}
	// 美股回测未达标：文案与 A 股一致，只作描述，不出“可买”。
	if out.Status != scoreStatusFailed || out.Text != "评分未通过回测，仅作描述" || out.Plan.Decision == planLong {
		t.Fatalf("score status = %q %q plan %+v", out.Status, out.Text, out.Plan)
	}

	// 改了美股账户规模，风险地图跟着变；A 股账户不受影响。
	settings, _ := st.RiskMapSettings(t.Context())
	settings.AccountUSD = 50000
	if _, err := st.SetRiskMapSettings(t.Context(), settings, time.Now()); err != nil {
		t.Fatal(err)
	}
	w = do(h, http.MethodGet, "/api/securities/us/NVDA/readbar", "", cookies, "")
	var out2 usReadbarResp
	_ = json.Unmarshal(w.Body.Bytes(), &out2)
	if out2.Risk == nil || out2.Risk.Settings.Account != 50000 {
		t.Fatalf("美股账户规模没生效：%+v", out2.Risk)
	}

	// 指数：读盘照常，不给风险地图。
	w = do(h, http.MethodGet, "/api/securities/us/SPX/readbar", "", cookies, "")
	var idx usReadbarResp
	if err := json.Unmarshal(w.Body.Bytes(), &idx); err != nil || w.Code != http.StatusOK {
		t.Fatalf("index = %d %s", w.Code, w.Body)
	}
	if idx.Tradable || idx.Risk != nil || idx.Reading == nil {
		t.Fatalf("指数不应有风险地图：%+v", idx)
	}
	// 指数的价位是点数，不写美元。
	if lines := strings.Join(idx.Lines, ""); strings.Contains(lines, "美元") || !strings.Contains(lines, " 点") {
		t.Fatalf("指数读盘应写点：%q", idx.Lines)
	}
	assertRuleClean(t, "us index readbar", strings.Join(idx.Lines, "\n"), &facts.Pack{Kind: "readbar", Facts: idx.Facts})

	for _, bad := range []string{"/api/securities/us/600519/readbar", "/api/securities/us/%5EGSPC/readbar"} {
		if w := do(h, http.MethodGet, bad, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, w.Code)
		}
	}
}

func TestRiskSettingsForUS(t *testing.T) {
	d := readbar.DefaultRiskSettings()
	if d.AccountUSD != 10000 || d.ForUS().Account != 10000 || d.ForUS().RiskPct != d.RiskPct {
		t.Fatalf("defaults = %+v", d)
	}
	// 老配置里没有美股账户：按默认 1 万美元。
	if v := (readbar.RiskSettings{Account: 200000}).Normalize(); v.AccountUSD != 10000 || v.Account != 200000 {
		t.Fatalf("normalize = %+v", v)
	}
}
