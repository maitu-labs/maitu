package quote

import (
	"context"
	"testing"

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

func TestSaneQuote(t *testing.T) {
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
		ok, why := saneQuote(Quote{Price: c.price, PreClose: c.pre}, c.ref)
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
	refs := map[Key][2]any{etf: {4.078, "2026-12-18"}, moutai: {1516.44, "2026-12-18"}, stale: {1.0, "2026-10-01"}}
	h.engine.guard = newPriceGuard(func(_ context.Context, k Key) (float64, string, bool) {
		r, ok := refs[k]
		if !ok {
			return 0, "", false
		}
		return r[0].(float64), r[1].(string), true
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
	h.engine.guard = newPriceGuard(func(_ context.Context, k Key) (float64, string, bool) { return 4.078, "2026-12-18", true })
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
