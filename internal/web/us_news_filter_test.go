package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
)

// loadUSNewsSample 读腾讯个股资讯的实录样本（2026-12-21，已按 us-market 0.2.0 的转换规则变成 news.list 的返回形状）。
func loadUSNewsSample(t *testing.T, code string) ds.MarketNews {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "us_news_"+code+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var n ds.MarketNews
	if err := json.Unmarshal(b, &n); err != nil {
		t.Fatal(err)
	}
	if len(n.Items) != 20 {
		t.Fatalf("%s 样本应有 20 条，读到 %d 条", code, len(n.Items))
	}
	return n
}

// Y7 固定样本：AAPL 每一条标题都含“苹果”或 AAPL；ACU 过滤后 0 条；BABA 有结果。
func TestFilterUSNewsSamples(t *testing.T) {
	t.Run("AAPL", func(t *testing.T) {
		n := loadUSNewsSample(t, "AAPL")
		kept, dropped := filterUSNews("AAPL", usNewsName("苹果"), n.Items)
		if len(kept) != 14 || dropped != 6 {
			t.Fatalf("留 %d 条、滤掉 %d 条，应为 14 / 6", len(kept), dropped)
		}
		for _, it := range kept {
			if !strings.Contains(it.Title, "苹果") && !strings.Contains(it.Title, "AAPL") {
				t.Errorf("留下了标题不含“苹果”或 AAPL 的：%s", it.Title)
			}
		}
		// 有 mentions 但没有 AAPL 的（京东方“抢跑”iPad Air OLED）、没有 mentions 且标题不含“苹果”的（iPhone 18 元旦前后量产）都不留
		for _, it := range kept {
			if strings.Contains(it.Title, "京东方") || strings.Contains(it.Title, "iPhone 18元旦") || strings.Contains(it.Title, "高通") {
				t.Errorf("不该留下：%s", it.Title)
			}
		}
		// 没有 mentions、标题含“苹果”的按中文名留下
		if !hasTitle(kept, "苹果头显控制器专利曝光") {
			t.Error("没有 mentions、标题含“苹果”的应留下")
		}
		// 顺带提及挡不住（C3：验收不承诺）
		if !hasTitle(kept, "爱施德：拟向苹果公司申请") {
			t.Error("“爱施德…苹果公司”按规则会留下（顺带提及）")
		}
		// 标题以“苹果”开头的 5 条排在前面，组内按时间从新到旧
		for i, it := range kept {
			if lead := strings.HasPrefix(it.Title, "苹果"); lead != (i < 5) || it.Lead != lead {
				t.Fatalf("第 %d 条 %q lead=%v，以“苹果”开头的应恰好是前 5 条", i, it.Title, it.Lead)
			}
			if i > 0 && it.Lead == kept[i-1].Lead && it.PublishedAt > kept[i-1].PublishedAt {
				t.Fatalf("组内应按时间从新到旧：%q 在 %q 后面", it.Title, kept[i-1].Title)
			}
		}
		for _, it := range kept {
			if it.URL != "" && !strings.HasPrefix(it.URL, "https://") && !strings.HasPrefix(it.URL, "http://") {
				t.Errorf("外链应只有 http/https：%s", it.URL)
			}
		}
	})
	t.Run("BABA", func(t *testing.T) {
		n := loadUSNewsSample(t, "BABA")
		kept, dropped := filterUSNews("BABA", usNewsName("阿里巴巴"), n.Items)
		if len(kept) != 2 || dropped != 18 {
			t.Fatalf("留 %d 条、滤掉 %d 条，应为 2 / 18", len(kept), dropped)
		}
		if !kept[0].Lead || !strings.HasPrefix(kept[0].Title, "阿里巴巴盘前上涨") {
			t.Fatalf("以“阿里巴巴”开头的应排第一：%+v", kept)
		}
	})
	t.Run("ACU", func(t *testing.T) {
		n := loadUSNewsSample(t, "ACU")
		// 清单里 ACU 叫 “Acme United Corporation.”：没有汉字，按没有中文名处理，一条不留（宿主根本不请求）
		if usNewsName("Acme United Corporation.") != "" {
			t.Fatal("不含汉字的名称应视为没有中文名")
		}
		if kept, _ := filterUSNews("ACU", "", n.Items); len(kept) != 0 {
			t.Fatalf("没有中文名应一条不留，留了 %d 条", len(kept))
		}
		// 即使清单以后给了中文译名：腾讯把印度 ACME Solar 标成 ACU（mentions 也错），标题里既没有译名也没有整词 ACU，一条不留
		if kept, _ := filterUSNews("ACU", usNewsName("艾克美联合"), n.Items); len(kept) != 0 {
			t.Fatalf("ACU 应 0 条，留了 %d 条：%v", len(kept), kept[0].Title)
		}
	})
}

func hasTitle(items []usNewsItem, prefix string) bool {
	for _, it := range items {
		if strings.HasPrefix(it.Title, prefix) {
			return true
		}
	}
	return false
}

func TestUSTitleHasCode(t *testing.T) {
	cases := []struct {
		title, code string
		want        bool
	}{
		{"AAPL 盘前涨 2%", "AAPL", true},
		{"苹果（AAPL.O）发布财报", "AAPL", false}, // 后面紧跟 .O：是带交易所后缀的另一种写法，不按整词算
		{"苹果(AAPL)发布财报", "AAPL", true},
		{"关注 AAPL.", "AAPL", true},
		{"AAPLX 基金", "AAPL", false},
		{"XAAPL", "AAPL", false},
		{"伯克希尔 BRK.B 增持", "BRK.B", true},
		{"BRK.BX", "BRK.B", false},
		{"ON 半导体", "ON", false}, // 1–2 个字母的代码只按中文简称
		{"A 股收盘", "A", false},
		{"", "AAPL", false},
	}
	for _, c := range cases {
		if got := usTitleHasCode(c.title, c.code); got != c.want {
			t.Errorf("usTitleHasCode(%q, %q) = %v，应为 %v", c.title, c.code, got, c.want)
		}
	}
}

// mentions 全等比较；没有 mentions 时只按中文简称（标题含代码也不够）；有 mentions 时标题含整词代码也算。
func TestFilterUSNewsRules(t *testing.T) {
	items := []ds.MarketNewsItem{
		{ID: "1", Title: "阿里巴巴美股盘前涨", PublishedAt: 3, Mentions: []string{"BABAF"}},      // mentions 只有 BABAF：不留
		{ID: "2", Title: "BABA 期权成交放量", PublishedAt: 2},                                 // 没有 mentions、标题只有代码：不留
		{ID: "3", Title: "BABA 期权成交放量（二）", PublishedAt: 1, Mentions: []string{"BABA"}},  // mentions 有、标题含整词代码：留
		{ID: "4", Title: "早盘：阿里巴巴领涨中概", PublishedAt: 4, Mentions: []string{"09988.HK"}}, // mentions 有但没有 BABA：不留
		{ID: "5", Title: "港股收评：阿里巴巴涨 3%", PublishedAt: 5},                               // 没有 mentions、标题含中文名：留
	}
	kept, dropped := filterUSNews("BABA", "阿里巴巴", items)
	if dropped != 3 || len(kept) != 2 || kept[0].ID != "3" || !kept[0].Lead || kept[1].ID != "5" || kept[1].Lead {
		t.Fatalf("kept=%+v dropped=%d", kept, dropped)
	}
	if usNewsLead("爱施德：拟向苹果公司申请", "苹果", "AAPL") {
		t.Fatal("标题中间出现简称不算以简称开头")
	}
	if usNewsName("  苹果 ") != "苹果" || usNewsName("") != "" || usNewsName("Apple Inc.") != "" {
		t.Fatal("usNewsName")
	}
	if !usNewsLead("【券商聚焦】苹果获上调评级", "苹果", "AAPL") {
		t.Fatal("开头的“【栏目】”标签后面紧跟简称，算以简称开头")
	}
}
