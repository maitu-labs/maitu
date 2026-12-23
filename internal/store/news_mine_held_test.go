package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store/storetest"
)

// v7 N2b：资讯“与我相关”纳入模拟盘持仓；场内基金只收标题里带它名称或代码的资讯（v6.1 P2-4）。
func TestNewsMineIncludesSimHoldings(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	if err := st.SaveNames(ctx, map[string]string{"510300": "沪深300ETF华泰柏瑞", "000333": "美的集团"}, now); err != nil {
		t.Fatal(err)
	}
	items := []ds.NewsItem{
		{ID: "n:stock", Source: "eastmoney_notice", TS: ms(10 * time.Minute), Title: "美的集团：关于回购股份的进展公告", Codes: []string{"000333"}, Market: "cn"},
		{ID: "n:etf-broad", Source: "eastmoney_102", TS: ms(9 * time.Minute), Title: "A股收盘：三大指数集体上涨 沪深300涨0.5%", Importance: 1, Codes: []string{"510300"}, Market: "cn"},
		{ID: "n:etf-own", Source: "eastmoney_102", TS: ms(8 * time.Minute), Title: "沪深300ETF份额连续 5 日增加", Importance: 1, Codes: []string{"510300"}, Market: "cn"},
		{ID: "n:other", Source: "eastmoney_notice", TS: ms(7 * time.Minute), Title: "某公司股东大会决议公告", Codes: []string{"600000"}, Market: "cn"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	mineIDs := func() map[string]bool {
		t.Helper()
		list, err := st.News(ctx, NewsQuery{Limit: 50, Category: NewsCatMine, Now: now.UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, n := range list {
			if !n.Mine {
				t.Fatalf("“与我相关”列表里的 %s 没有 mine 标记", n.ID)
			}
			out[n.ID] = true
		}
		return out
	}
	if got := mineIDs(); len(got) != 0 {
		t.Fatalf("还没有持仓时不应有与我相关：%v", got)
	}

	// 模拟盘买入美的和沪深 300 ETF（待成交买单也算即将持有，与 SimHeldCodes 同口径）。
	acct, err := st.CreateSimAccount(ctx, SimAccount{Name: "测试", Cash: 1_000_000}, now)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := st.InsertSimOrders(ctx, acct, []sim.Order{
		{Code: "000333", Kind: "stock", Side: "buy", Qty: 100, PlacedDate: "2026-12-18", Source: "manual"},
		{Code: "510300", Kind: "fund", Side: "buy", Qty: 1000, PlacedDate: "2026-12-18", Source: "manual"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	got := mineIDs()
	if !got["n:stock"] || !got["n:etf-own"] || got["n:etf-broad"] || got["n:other"] {
		t.Fatalf("持仓个股的资讯、带 ETF 名称的资讯算与我相关；挂在 ETF 上的大盘新闻和无关资讯不算：%v", got)
	}
	counts, err := st.NewsCounts(ctx, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Mine.Total != 2 {
		t.Fatalf("“与我相关”分类应为 2 条，got %+v", counts.Mine)
	}
	// 持仓个股的 0 级公告不再被当作“与我无关的噪声”。
	all, err := st.News(ctx, NewsQuery{Limit: 50, HideNoise: true, Now: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if ids := newsIDs(all); ids["n:other"].ID != "" || ids["n:stock"].ID == "" {
		t.Fatalf("“全部”里应显示持仓的公告、隐藏无关的 0 级公告：%v", ids)
	}

	// 之后新到的资讯：入库时就判定。
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "n:stock2", Source: "cls_telegraph", TS: ms(time.Minute), Title: "美的集团发布新品", Importance: 1, Codes: []string{"000333"}, Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	if !mineIDs()["n:stock2"] {
		t.Fatal("持仓个股新到的资讯应立即算与我相关")
	}

	// 撤掉美的的待买入：不再持有，它的资讯不再算与我相关；ETF 照旧。
	if err := st.CancelSimOrder(ctx, acct, ids[0], now); err != nil {
		t.Fatal(err)
	}
	got = mineIDs()
	if got["n:stock"] || got["n:stock2"] || !got["n:etf-own"] {
		t.Fatalf("撤单后：%v", got)
	}
	// 删账户：全部清掉。
	if err := st.DeleteSimAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if got := mineIDs(); len(got) != 0 {
		t.Fatalf("删账户后不应再有与我相关：%v", got)
	}
}

func TestNewsMentionsFund(t *testing.T) {
	cases := []struct {
		title, code, name string
		want              bool
	}{
		{"沪深300ETF份额创新高", "510300", "沪深300ETF华泰柏瑞", true},
		{"510300 净申购 12 亿份", "510300", "沪深300ETF华泰柏瑞", true},
		{"A股收盘：沪深300涨0.5%", "510300", "沪深300ETF华泰柏瑞", false},
		{"沪深 300 ETF 放量", "510300", "沪深300ETF华泰柏瑞", true},
		{"某 LOF 基金分红", "161725", "招商中证白酒指数", false},
		{"招商中证白酒指数基金分红", "161725", "招商中证白酒指数", true},
	}
	for _, c := range cases {
		if got := NewsMentionsFund(c.title, c.code, c.name); got != c.want {
			t.Fatalf("%q/%s/%s: got %v", c.title, c.code, c.name, got)
		}
	}
}
