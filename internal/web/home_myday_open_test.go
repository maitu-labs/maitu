package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"market-thermometer/internal/store"
)

// v7 W1：开盘后 15 分钟内（9:30–9:45）不再挂上一交易日的“放量 x 倍”；开盘前（含集合竞价）仍回顾上一交易日，9:45 起按盘中折算。
func TestVolumeWarmupAfterOpen(t *testing.T) {
	b := mydayBase{kind: store.SecStock, days: volumeDays(2.4e6)}
	q := LiveQuote{Date: "2026-12-18", Amount: 2.4e7, Volume: 2.4e6, Price: 10}
	for _, c := range []struct {
		now    string
		warmup bool
	}{{"2026-12-21 09:20", false}, {"2026-12-21 09:30", true}, {"2026-12-21 09:31", true}, {"2026-12-21 09:44", true}, {"2026-12-21 09:45", false}, {"2026-12-19 09:31", false}} {
		m := volumeModeAt(shAt(t, c.now), testIsOpen)
		if m.Warmup != c.warmup {
			t.Fatalf("%s：Warmup=%v，应为 %v", c.now, m.Warmup, c.warmup)
		}
		r, _, ok := b.volume("510300", m, q)
		if c.warmup && (ok || len(r) > 0) {
			t.Fatalf("%s：开盘头 15 分钟不挂上一交易日的放量：%+v", c.now, r)
		}
		if !m.Intraday && !c.warmup && (!ok || len(r) != 1) {
			t.Fatalf("%s：开盘前与休市日仍看上一交易日全天：%v %+v", c.now, ok, r)
		}
	}
}

// v7 W1（v6.1 P2-4 的规则搬到今日页“我的”）：宽基 ETF 只收标题里点了它名字或代码的资讯，挂在它上面的大盘新闻不算它的情况；股票照旧。
func TestNewsReasonsSkipMarketNewsOnFunds(t *testing.T) {
	mine := map[string]bool{"510300": true, "600519": true}
	funds := map[string]string{"510300": "沪深300ETF华泰柏瑞"}
	news := []store.NewsRecord{
		{ID: "a", TS: 1, Title: "A股收盘：三大指数涨跌不一，沪深300 收跌 0.3%", Codes: []string{"510300", "600519"}, Importance: 2},
		{ID: "b", TS: 2, Title: "ETF开盘：港股通互联网ETF涨2.50%", Codes: []string{"510300"}, Importance: 2},
	}
	got := newsReasons(news, mine, funds)
	if len(got["510300"]) != 0 {
		t.Fatalf("大盘新闻不挂在 ETF 上：%+v", got["510300"])
	}
	if len(got["600519"]) != 1 {
		t.Fatalf("股票照旧收关联资讯：%+v", got["600519"])
	}
	news = append(news, store.NewsRecord{ID: "c", TS: 3, Title: "沪深300ETF 份额连续三日净流入", Codes: []string{"510300"}, Importance: 1},
		store.NewsRecord{ID: "d", TS: 4, Title: "510300 今日成交创近月新高", Codes: []string{"510300"}, Importance: 1})
	got = newsReasons(news, mine, funds)
	if r := got["510300"]; len(r) != 1 || r[0].Href != "#/news/d?category=all" || r[0].Detail != "510300 今日成交创近月新高（今天共 2 条相关资讯）" {
		t.Fatalf("点了名字或代码的才算，计数也只算这些：%+v", r)
	}
}

// v7 W1：Go 和前端（portfolioModel.ts）的 newsMentionsFund 共用 testdata/news_mentions_fund.json 这组用例，
// 前端那份在 web/src/pages/today/newsMentionsFund.test.mjs 里跑同一个文件。
func TestNewsMentionsFund(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "news_mentions_fund.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []struct {
			Title, Code, Name string
			Want              bool
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Cases) < 10 {
		t.Fatalf("用例：%v %d", err, len(doc.Cases))
	}
	for _, c := range doc.Cases {
		if got := newsMentionsFund(c.Title, c.Code, c.Name); got != c.Want {
			t.Errorf("%q / %s %s → %v，应为 %v", c.Title, c.Code, c.Name, got, c.Want)
		}
	}
}
