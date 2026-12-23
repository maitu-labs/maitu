package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func TestClassifyNewsRules(t *testing.T) {
	industry := []string{"半导体", "白酒"}
	cases := []struct {
		name string
		item ds.NewsItem
		want string
	}{
		{"公告标签", ds.NewsItem{Source: "sina_724", Title: "贵州茅台：拟回购股份", Tags: []string{"announcement"}, Market: "cn"}, NewsCatAnnouncement},
		{"公告来源", ds.NewsItem{Source: "eastmoney_notice", Title: "关于召开股东大会的通知", Market: "cn"}, NewsCatAnnouncement},
		{"交易所公告归加密", ds.NewsItem{Source: "okx_announce", Title: "OKX 将上线新币", Tags: []string{"announcement"}, Market: "crypto"}, NewsCatCrypto},
		{"加密市场", ds.NewsItem{Source: "coindesk_rss", Title: "Bitcoin rallies", Market: "crypto"}, NewsCatCrypto},
		{"海外市场标记", ds.NewsItem{Source: "x", Title: "某公司发布财报", Market: "us"}, NewsCatOverseas},
		{"海外关键词", ds.NewsItem{Source: "wallstreetcn", Title: "隔夜美股三大指数收涨，纳指涨1.2%", Market: "global"}, NewsCatOverseas},
		{"欧洲央行不算国内宏观", ds.NewsItem{Source: "cls_telegraph", Title: "欧洲央行维持利率不变", Market: "cn"}, NewsCatOverseas},
		{"宏观关键词", ds.NewsItem{Source: "cls_telegraph", Title: "央行：下调存款准备金率0.25个百分点", Market: "cn"}, NewsCatMacro},
		{"宏观英文缩写不分大小写", ds.NewsItem{Source: "sina_724", Title: "11月cpi同比上涨0.2%", Market: "cn"}, NewsCatMacro},
		{"美联储按宏观表", ds.NewsItem{Source: "cls_telegraph", Title: "美联储理事：明年降息空间有限", Market: "cn"}, NewsCatMacro},
		{"LLM 板块", ds.NewsItem{Source: "sina_724", Title: "某消息", Market: "cn", LLMsectors: []string{"电力"}}, NewsCatIndustry},
		{"板块名命中", ds.NewsItem{Source: "sina_724", Title: "半导体设备招标量环比增长", Market: "cn"}, NewsCatIndustry},
		{"行业兜底关键词", ds.NewsItem{Source: "sina_724", Title: "光伏组件价格企稳", Market: "cn"}, NewsCatIndustry},
		{"盘中异动归市场", ds.NewsItem{Source: "tdx_unusual", Title: "半导体龙头大单托盘", Market: "cn"}, NewsCatMarket},
		{"其余归市场", ds.NewsItem{Source: "sina_724", Title: "沪指午后震荡", Market: "cn"}, NewsCatMarket},
		{"正文开头也参与", ds.NewsItem{Source: "sina_724", Title: "快讯", Content: "国常会部署稳增长举措", Market: "cn"}, NewsCatMacro},
	}
	for _, c := range cases {
		if got := ClassifyNews(c.item, industry); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestNewsCategoryStoredAndRecomputed(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		{ID: "a:1", Source: "sina_724", TS: now, Title: "沪指午后震荡", Market: "cn"},
		{ID: "a:2", Source: "cls_telegraph", TS: now, Title: "央行开展逆回购操作", Market: "cn"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := st.NewsByIDs(ctx, []string{"a:1", "a:2"})
	if err != nil || len(got) != 2 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	byID := map[string]string{}
	for _, item := range got {
		byID[item.ID] = item.Category
	}
	if byID["a:1"] != NewsCatMarket || byID["a:2"] != NewsCatMacro {
		t.Fatalf("categories=%v", byID)
	}
	// LLM 板块标签晚到：市场 → 行业；宏观不受影响。
	if err := st.SaveNewsLLMTag(ctx, "a:1", "利好", []string{"半导体"}, 0.8); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNewsLLMTag(ctx, "a:2", "利好", []string{"银行"}, 0.8); err != nil {
		t.Fatal(err)
	}
	got, _ = st.NewsByIDs(ctx, []string{"a:1", "a:2"})
	for _, item := range got {
		byID[item.ID] = item.Category
	}
	if byID["a:1"] != NewsCatIndustry || byID["a:2"] != NewsCatMacro {
		t.Fatalf("after llm tags=%v", byID)
	}
	// 重复抓取时保留已有的板块标签，不把行业改回市场。
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "a:1", Source: "sina_724", TS: now, Title: "沪指午后震荡", Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.NewsByIDs(ctx, []string{"a:1"})
	if len(got) != 1 || got[0].Category != NewsCatIndustry {
		t.Fatalf("refetch category=%+v", got)
	}
	// 旧库回填：清空分类后重新回填。
	if _, err := st.db.Exec(`UPDATE news_item SET category=''`); err != nil {
		t.Fatal(err)
	}
	if err := st.backfillNewsCategory(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = st.NewsByIDs(ctx, []string{"a:1", "a:2"})
	for _, item := range got {
		byID[item.ID] = item.Category
	}
	if byID["a:1"] != NewsCatIndustry || byID["a:2"] != NewsCatMacro {
		t.Fatalf("backfill=%v", byID)
	}
}
