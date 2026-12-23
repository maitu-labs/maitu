package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
)

type batchSource struct{}

func (batchSource) Name() string  { return "tencent" }
func (batchSource) Label() string { return "腾讯批量报价" }
func (batchSource) MaxBatch() int { return 80 }
func (batchSource) Stamped() bool { return true }
func (batchSource) Close()        {}
func (batchSource) Quotes(_ context.Context, _ quote.Lane, keys []quote.Key) (map[quote.Key]quote.Quote, error) {
	out := map[quote.Key]quote.Quote{}
	for _, k := range keys {
		q := quote.Quote{Kind: k.Kind, Code: k.Code, Price: 11, PreClose: 10, Open: 10, Volume: 100, Source: "tencent", Bids: []quote.Level{{Price: 11, Vol: 1}}}
		if k.Code == "603360" {
			q = quote.Quote{Kind: k.Kind, Code: k.Code, Price: 13.13, PreClose: 13.13, Halted: true, Source: "tencent"}
		}
		out[k] = q
	}
	return out, nil
}

func TestQuotesBatch(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	if err := st.SaveNames(t.Context(), map[string]string{"600519": "贵州茅台", "603360": "百傲化学"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.quoteEngine = quote.New(quote.Options{Sources: []quote.Source{batchSource{}}, Names: srv.quoteNames, Trading: func(time.Time) bool { return true }})
	defer srv.quoteEngine.Close()
	srv.indexNames = func(_ context.Context, keys []string) (map[string]string, error) {
		if len(keys) != 1 || keys[0] != "sz399986" {
			t.Errorf("只查名单之外的指数：%v", keys)
		}
		return map[string]string{"sz399986": "中证银行"}, nil
	}
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	rows := getJSON(t, h, cookies, "/api/quotes?keys=stock:600519,stock:603360,index:sz399986,stock:600519,index:sh000300").([]any)
	if len(rows) != 4 {
		t.Fatalf("rows = %v", rows)
	}
	mt, ba, idx := rows[0].(map[string]any), rows[1].(map[string]any), rows[2].(map[string]any)
	if mt["name"] != "贵州茅台" || mt["price"] != float64(11) || mt["preClose"] != float64(10) || mt["trading"] != true || mt["halted"] != false || mt["bids"] != nil {
		t.Fatalf("茅台：%v", mt)
	}
	if ba["halted"] != true || ba["name"] != "百傲化学" {
		t.Fatalf("停牌：%v", ba)
	}
	if idx["name"] != "中证银行" {
		t.Fatalf("指数名称：%v", idx)
	}
	if hs := rows[3].(map[string]any); hs["name"] != "沪深300" { // 没有人在看的内置指数：行情源不给名称，用本地名单
		t.Fatalf("内置指数名称：%v", hs)
	}
	for _, bad := range []string{"stock:abc", "index:000300", "stock:" + strings.Repeat("6", 7)} {
		rec := do(h, http.MethodGet, "/api/quotes?keys="+bad, "", cookies, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s → %d", bad, rec.Code)
		}
	}
}

// 看盘能打开的指数在引擎名单里都有名称，标题不会停在“名称同步中”。
func TestEngineIndexNamesCoverMajorIndices(t *testing.T) {
	for _, d := range ds.MajorIndices {
		if quote.IndexName(d.Market+d.Code) == "" {
			t.Errorf("%s %s 不在 quote.indexNames 里", d.Code, d.Name)
		}
	}
	for _, d := range radarIndices {
		if _, ok := ds.LookupStrategyIndex(d.Code); !ok && !d.IsTR {
			t.Errorf("估值雷达的 %s %s 在看盘页打不开", d.Code, d.Name)
		}
	}
}
