package web

// v8-G3（G3b，方案 4.3、C3）：美股个股资讯的相关性过滤（纯函数，固定样本测试见 us_news_filter_test.go）。
//
// 腾讯个股资讯是按名称关键词匹配的，不是按代码：会串到同名公司（ACU 的资讯全是印度 ACME Solar），
// 腾讯自己标的 title_mention（插件转成 mentions）也会标错。所以一条资讯两条都满足才留下：
//  1. 上游标了 mentions 时，mentions 里要有这只的代码（全等比较，BABAF 不等于 BABA）；
//  2. 标题里出现中文简称，或出现代码（按整词；代码只有 1–2 个字母的，如 A、ON，只按中文简称）。
// 这一条没有 mentions 时退回只按中文简称匹配。
// 排序：标题以中文简称开头或含代码的排前面，其余按发布时间从新到旧。
// 挡不住“顺带提及”（“爱施德：拟向苹果公司申请赊销额度”会留下），页面上常驻一句“按名称匹配，可能含顺带提及”。

import (
	"sort"
	"strings"
	"unicode"

	ds "market-thermometer/internal/datasource"
)

// usNewsName 返回可用于匹配的中文简称：去掉首尾空白；不含汉字的（如 ACU 的 “Acme United Corporation.”）返回空串，
// 表示这只没有中文名，不请求资讯、不出现资讯页签。
func usNewsName(nameCN string) string {
	name := strings.TrimSpace(nameCN)
	for _, r := range name {
		if unicode.Is(unicode.Han, r) {
			return name
		}
	}
	return ""
}

// usTitleHasCode 判断标题里是否以整词出现代码（前后不是字母、数字或点）。代码不足 3 个字符时不按代码匹配。
func usTitleHasCode(title, code string) bool {
	if len(code) < 3 {
		return false
	}
	for from := 0; from < len(title); {
		i := strings.Index(title[from:], code)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(code)
		if !usCodeRune(title, i-1, true) && !usCodeRune(title, end, false) {
			return true
		}
		from = i + 1
	}
	return false
}

// usCodeRune 判断 title 在字节位置 pos（前一个或后一个字符）是否是代码的一部分（ASCII 字母、数字或点）。
func usCodeRune(title string, pos int, before bool) bool {
	if pos < 0 || pos >= len(title) {
		return false
	}
	c := title[pos]
	if !before && c == '.' { // 句末的点不算代码的一部分：“…AAPL.” 仍算提到；“BRK.B” 里的点在代码本身里
		if pos+1 >= len(title) {
			return false
		}
		n := title[pos+1]
		return n >= 'A' && n <= 'Z' || n >= 'a' && n <= 'z' || n >= '0' && n <= '9'
	}
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.'
}

func usMentionsHas(mentions []string, code string) bool {
	for _, m := range mentions {
		if m == code {
			return true
		}
	}
	return false
}

// usNewsLead 判断一条资讯是否排在前面：标题以中文简称开头（跳过开头的空白和“【栏目】”这类标签），或标题含代码。
func usNewsLead(title, name, code string) bool {
	t := strings.TrimSpace(title)
	if rest, ok := strings.CutPrefix(t, "【"); ok {
		if _, after, found := strings.Cut(rest, "】"); found {
			t = strings.TrimSpace(after)
		}
	}
	return strings.HasPrefix(t, name) || usTitleHasCode(title, code)
}

// filterUSNews 按上面的规则过滤并排序，返回留下的条目（Lead 标出排在前面的）与被滤掉的条数。name 为空（没有中文名）时一条不留。
func filterUSNews(code, name string, items []ds.MarketNewsItem) (kept []usNewsItem, dropped int) {
	if name == "" {
		return nil, len(items)
	}
	for _, it := range items {
		var ok bool
		if len(it.Mentions) > 0 {
			ok = usMentionsHas(it.Mentions, code) && (strings.Contains(it.Title, name) || usTitleHasCode(it.Title, code))
		} else {
			ok = strings.Contains(it.Title, name)
		}
		if !ok {
			dropped++
			continue
		}
		kept = append(kept, usNewsItem{ID: it.ID, Title: it.Title, URL: it.URL, Source: it.Source, PublishedAt: it.PublishedAt,
			Lead: usNewsLead(it.Title, name, code)})
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].Lead != kept[j].Lead {
			return kept[i].Lead
		}
		return kept[i].PublishedAt > kept[j].PublishedAt
	})
	return kept, dropped
}

// usNewsItem 是资讯页签的一条（第三方文本，前端按纯文本显示，链接只放行 http/https）。
type usNewsItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url,omitempty"`
	Source      string `json:"source,omitempty"`
	PublishedAt int64  `json:"publishedAt"` // Unix 毫秒
	Lead        bool   `json:"lead,omitempty"`
}
