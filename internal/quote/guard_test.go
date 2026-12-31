package quote

import (
	"context"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"
)

// 2026-12-21 盘中实测：gotdx 批量报价一律按分解码，场内基金放大 10 倍；分时、逐笔只认 51/56/58/15 开头的基金。
func TestTDXUnitConversion(t *testing.T) {
	etf := Key{KindFund, "510300"}
	szETF := Key{KindFund, "159919"}
	lof := Key{KindFund, "161725"}
	shLOF := Key{KindFund, "501018"}
	reit := Key{KindFund, "508000"}
	szREIT := Key{KindFund, "180101"}
	idx := Key{KindIndex, "sh000300"}
	cases := []struct {
		k             Key
		quoteIn, want float64 // 批量报价
		detailIn      float64 // 分时、逐笔
		detailWant    float64
	}{
		{etf, 40.76, 4.076, 4.076, 4.076},
		{szETF, 42.62, 4.262, 4.262, 4.262},
		{lof, 6.1, 0.61, 6.11, 0.611},
		{shLOF, 19.06, 1.906, 19.07, 1.907},
		{reit, 15.85, 1.585, 15.84, 1.584},
		{szREIT, 13.78, 1.378, 13.78, 1.378},
		{moutai, 1522.01, 1522.01, 1522.01, 1522.01},
		{pingan, 11.97, 11.97, 11.97, 11.97},
		{idx, 4003.2, 4003.2, 4004.22, 4004.22},
		{Key{KindStock, "510300"}, 40.76, 4.076, 4.076, 4.076}, // 种类标错也按代码识别基金
	}
	for _, c := range cases {
		if got := c.k.quotePrice(c.quoteIn); got != c.want {
			t.Errorf("%s quote %v → %v, want %v", c.k, c.quoteIn, got, c.want)
		}
		if got := c.k.detailPrice(c.detailIn); got != c.detailWant {
			t.Errorf("%s detail %v → %v, want %v", c.k, c.detailIn, got, c.detailWant)
		}
	}
	if got := TDXQuotePrice(MarketSH, "510300", false, 40.76); got != 4.076 {
		t.Fatalf("TDXQuotePrice etf = %v", got)
	}
	if got := TDXQuotePrice(MarketSH, "000300", true, 4003.2); got != 4003.2 {
		t.Fatalf("TDXQuotePrice index = %v", got)
	}
	// 深市 000001 是平安银行、沪市 000001 是上证指数：都不是基金
	if TDXFundCode(MarketSZ, "000001") || TDXFundCode(MarketSH, "600519") || !TDXFundCode(MarketSZ, "159915") || !TDXFundCode(MarketSH, "588000") {
		t.Fatal("TDXFundCode")
	}
}

func TestTDXQuoteScalesFundPricesAndDepth(t *testing.T) {
	item := proto.SecurityQuote{Market: 1, Code: "510300", Price: 40.76, Close: 40.76, PreClose: 40.78, Open: 40.74, High: 40.78, Low: 40.71, Vol: 100,
		BidLevels: []proto.Level{{Price: 40.75, Vol: 10}}, AskLevels: []proto.Level{{Price: 40.76, Vol: 5}}}
	q, ok := tdxQuote(Key{KindFund, "510300"}, item, sh("10:00:00"))
	if !ok || q.Price != 4.076 || q.PreClose != 4.078 || q.Open != 4.074 || q.High != 4.078 || q.Low != 4.071 {
		t.Fatalf("fund quote not rescaled: %+v", q)
	}
	if q.Bids[0].Price != 4.075 || q.Asks[0].Price != 4.076 {
		t.Fatalf("fund depth not rescaled: %+v %+v", q.Bids, q.Asks)
	}
	if q.ChangePct == 0 || q.ChangePct < -0.001 || q.ChangePct > 0 {
		t.Fatalf("change pct should be about -0.05%%: %v", q.ChangePct)
	}
	stock, _ := tdxQuote(moutai, proto.SecurityQuote{Market: 1, Code: "600519", Price: 1522.01, PreClose: 1516.44}, sh("10:00:00"))
	if stock.Price != 1522.01 || stock.PreClose != 1516.44 {
		t.Fatalf("stock quote changed: %+v", stock)
	}
}

func TestSanePrice(t *testing.T) {
	cases := []struct {
		name            string
		price, pre, ref float64
		ok              bool
	}{
		{"normal", 4.076, 4.078, 4.078, true},
		{"etf x10", 40.76, 40.78, 4.078, false},
		{"price x10 only", 40.76, 4.078, 4.078, false},
		{"limit up 30%", 13, 10, 10, true},
		{"ex-rights 10转10", 5.2, 5, 10, true},
		{"ex-rights 10转30", 2.6, 2.5, 10, true},
		{"price /10", 0.4076, 4.078, 4.078, false},
		{"no preclose uses ref", 4.1, 0, 4.078, true},
		{"no preclose x10", 41, 0, 4.078, false},
	}
	for _, c := range cases {
		ok, why := SanePrice(c.price, c.pre, c.ref)
		if ok != c.ok {
			t.Errorf("%s: ok=%v (%s), want %v", c.name, ok, why, c.ok)
		}
	}
}

// 首选源价格偏离本地收盘（单位错）：该笔不采用，由备源补上；状态接口记一笔。本地日线太旧时不核对。
func TestEngineGuardRejectsScaledQuote(t *testing.T) {
	h := newHarness(t, "10:00:00")
	etf := Key{KindFund, "510300"}
	stale := Key{KindFund, "513100"}
	refs := map[Key][2]any{etf: {4.078, "2026-12-10"}, moutai: {1516.44, "2026-12-10"}, stale: {1.0, "2026-10-01"}}
	h.engine.guard = newPriceGuard(func(_ context.Context, k Key) (float64, string, error) {
		r, ok := refs[k]
		if !ok {
			return 0, "", nil
		}
		return r[0].(float64), r[1].(string), nil
	})
	h.tdx.set(etf, 40.76, 1000)
	h.tdx.board[etf] = Quote{Kind: etf.Kind, Code: etf.Code, Price: 40.76, PreClose: 40.78, Volume: 1000}
	h.tencent.board = map[Key]Quote{etf: {Kind: etf.Kind, Code: etf.Code, Price: 4.076, PreClose: 4.078, Volume: 1000}}
	h.both(moutai, 1520, 500)
	h.tdx.board[moutai] = Quote{Kind: moutai.Kind, Code: moutai.Code, Price: 1520, PreClose: 1516.44, Volume: 500}
	h.tdx.board[stale] = Quote{Kind: stale.Kind, Code: stale.Code, Price: 3, PreClose: 2.9, Volume: 10}
	h.engine.SetInterest([]Key{etf, moutai, stale}, nil)
	h.pollList()
	got := map[Key]Quote{}
	for _, q := range h.rec.quotes(h.rec.take()) {
		got[q.Key()] = q
	}
	if q := got[etf]; q.Source != "tencent" || q.Price != 4.076 {
		t.Fatalf("scaled tdx quote must be replaced by backup: %+v", q)
	}
	if q := got[moutai]; q.Source != "tdx" || q.Price != 1520 {
		t.Fatalf("sane quote kept: %+v", q)
	}
	if q := got[stale]; q.Source != "tdx" {
		t.Fatalf("stale local close must not be used to reject: %+v", q)
	}
	st := h.engine.guard.status(h.clock.now())
	if st.Rejected["tdx"] != 1 || st.Last == "" {
		t.Fatalf("guard status: %+v", st)
	}
}

// 所有源的价格都不合理：推一笔不带价格的“报价待核”占位（昨收用本地收盘），不合成分时与 K 线。
func TestEngineGuardSuspectWhenAllSourcesBad(t *testing.T) {
	h := newHarness(t, "10:00:00")
	etf := Key{KindFund, "510300"}
	h.engine.guard = newPriceGuard(func(_ context.Context, k Key) (float64, string, error) { return 4.078, "2026-12-10", nil })
	bad := Quote{Kind: etf.Kind, Code: etf.Code, Price: 40.76, PreClose: 40.78, Volume: 1000}
	h.tdx.board = map[Key]Quote{etf: bad}
	h.tencent.board = map[Key]Quote{etf: bad}
	h.engine.SetInterest([]Key{etf}, nil)
	h.pollList()
	qs := h.rec.quotes(h.rec.take())
	if len(qs) != 1 {
		t.Fatalf("want one suspect frame, got %+v", qs)
	}
	q := qs[0]
	if !q.Suspect || q.Feed != "suspect" || q.Price != 0 || q.PreClose != 4.078 || len(q.Bids) != 0 {
		t.Fatalf("suspect frame: %+v", q)
	}
	// 恢复正常后推回真实价格，Suspect 回到 false
	h.tdx.board[etf] = Quote{Kind: etf.Kind, Code: etf.Code, Price: 4.076, PreClose: 4.078, Volume: 1200}
	h.clock.set(sh("10:00:05"))
	h.pollList()
	qs = h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Suspect || qs[0].Price != 4.076 || qs[0].Feed != "live" {
		t.Fatalf("recovered frame: %+v", qs)
	}
}

// v7 H1 跟进：本地日线落后几个交易日时，连板股的昨收会远高于本地收盘，上下限按涨跌幅限制放宽；单位错仍要拦住。
func TestSanePriceAgedLimitUps(t *testing.T) {
	cases := []struct {
		name            string
		price, pre, ref float64
		lag             int
		limit           float64
		ok              bool
	}{
		{"main board 5 limit-ups, local 4 days behind", 16.1, 16.1, 10, 4, 0.10, true}, // 10×1.1^5≈16.1，昨收 14.64×1.1
		{"chinext 3 limit-ups, local 3 days behind", 20.7, 17.28, 10, 3, 0.20, true},
		{"same chinext case without lag is rejected", 20.7, 17.28, 10, 0, 0.20, false},
		{"bj 2 limit-downs, local 2 days behind", 4.9, 4.9, 10, 2, 0.30, true},
		{"etf x10 with local 9 days behind still rejected", 40.76, 40.78, 4.078, 9, 0.10, false},
		// 上限封顶 5 倍（Fable 评审 #150）：落后再多天、涨跌幅再宽，单位错 ×10 也必须拦住
		{"bj x10 with local 9 days behind rejected", 92, 92.1, 9.21, 9, 0.30, false},
		{"chinext x10 with local 11 days behind rejected", 205, 205.3, 20.53, 11, 0.20, false},
		{"star x10 with local 11 days behind rejected", 1180, 1182, 118.2, 11, 0.20, false},
		{"bj 8 days behind, pre at 4.9x of local close passes", 49, 49, 10, 8, 0.30, true},
		{"bj 8 days behind, pre at 5.1x of local close rejected", 51, 51, 10, 8, 0.30, false},
		{"lower floor: pre at 1/60 rejected even with long lag", 0.17, 0.1667, 10, 20, 0.30, false},
		{"lower bound widened above floor: 7 bj limit-downs pass", 0.85, 0.85, 10, 8, 0.30, true},
		{"lag without limit falls back to fixed band", 16.1, 16.1, 10, 4, 0, false},
	}
	for _, c := range cases {
		if ok, why := SanePriceAged(c.price, c.pre, c.ref, c.lag, c.limit); ok != c.ok {
			t.Errorf("%s: ok=%v (%s), want %v", c.name, ok, why, c.ok)
		}
	}
}

func TestDailyLimitAndMissingSessions(t *testing.T) {
	for _, c := range []struct {
		market uint8
		code   string
		want   float64
	}{{MarketSH, "600519", 0.10}, {MarketSZ, "300750", 0.20}, {MarketSH, "688981", 0.20}, {MarketBJ, "920000", 0.30}, {MarketSH, "510300", 0.10}, {MarketSZ, "000001", 0.10}} {
		if got := DailyLimit(c.market, c.code); got != c.want {
			t.Errorf("DailyLimit(%d,%s)=%v want %v", c.market, c.code, got, c.want)
		}
	}
	mon := time.Date(2026, 12, 21, 10, 0, 0, 0, Shanghai) // 周一
	for _, c := range []struct {
		ref  string
		want int
	}{{"2026-12-18", 0}, {"2026-12-17", 1}, {"2026-12-14", 4}, {"2026-12-21", 0}, {"bad", 0}} {
		if got := MissingSessions(c.ref, mon, func(d time.Time) bool { return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday }); got != c.want {
			t.Errorf("MissingSessions(%s)=%d want %d", c.ref, got, c.want)
		}
	}
}

// 引擎：本地日线晚同步 3 天的创业板连板股不被误拦（以前昨收超过本地收盘 1.5 倍就判为单位错）。
func TestEngineGuardToleratesStaleLocalBars(t *testing.T) {
	h := newHarness(t, "10:00:00") // 2026-12-11 周五
	cy := Key{KindStock, "301234"}
	h.engine.guard = newPriceGuard(func(_ context.Context, k Key) (float64, string, error) { return 10, "2026-12-07", nil })
	h.tdx.board = map[Key]Quote{cy: {Kind: cy.Kind, Code: cy.Code, Price: 20.7, PreClose: 17.28, Volume: 100}}
	h.engine.SetInterest([]Key{cy}, nil)
	h.pollList()
	qs := h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Suspect || qs[0].Source != "tdx" || qs[0].Price != 20.7 {
		t.Fatalf("limit-up stock with stale local bars must pass: %+v", qs)
	}
}

func TestGuardCalendarLag(t *testing.T) {
	now := time.Date(2027, 1, 4, 10, 0, 0, 0, Shanghai)
	g := newPriceGuard(func(context.Context, Key) (float64, string, error) { return 10, "2026-12-30", nil })
	g.isTradingDay = func(_ context.Context, day string) bool { return day == "2026-12-31" }
	ref, ok := g.refClose(Key{KindStock, "600000"}, now)
	if !ok || ref.lag != 1 {
		t.Fatalf("元旦休市，只有 12 月 31 日缺收盘：%+v", ref)
	}
}
