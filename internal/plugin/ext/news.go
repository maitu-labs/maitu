package ext

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// ---- 外部新闻源 (news_source) ----
//
// 新闻属于不可信内容：source 一律改写为插件名（不能冒充内置源），标题与正文去掉控制字符并截断，
// url 只放行 http/https，条数、代码与标签数量都有上限。宿主计算的字段（分类、聚类、LLM 标签）不从插件读取。

const (
	maxNewsItems   = 500
	maxNewsTitle   = 300
	maxNewsContent = 5000
)

var newsCodeRE = regexp.MustCompile(`^[0-9]{6}$`)

type newsSource struct {
	p *Process
}

func (s *newsSource) Name() string { return s.p.manifest.Name }

// newsWire 只包含插件可以提供的字段。
type newsWire struct {
	ID         string   `json:"id"`
	TS         int64    `json:"ts"`
	Title      string   `json:"title"`
	Content    string   `json:"content"`
	URL        string   `json:"url"`
	Codes      []string `json:"codes"`
	Tags       []string `json:"tags"`
	Importance int      `json:"importance"`
	Market     string   `json:"market"`
}

type newsPage struct {
	Items      []newsWire `json:"items"`
	NextCursor string     `json:"nextCursor"`
}

func (s *newsSource) Fetch(ctx context.Context, cursor string) ([]ds.NewsItem, string, error) {
	var res newsPage
	params := map[string]any{}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if err := s.p.Call(ctx, "news.fetch", params, &res); err != nil {
		return nil, "", unwrapRPC(err)
	}
	items, err := cleanNews(s.Name(), res.Items, clock())
	if err != nil {
		return nil, "", fmt.Errorf("插件 %s 返回的新闻不合法：%w", s.Name(), err)
	}
	return items, truncate(res.NextCursor, 500), nil
}

func cleanNews(source string, in []newsWire, now time.Time) ([]ds.NewsItem, error) {
	if len(in) > maxNewsItems {
		return nil, fmt.Errorf("一次返回 %d 条，超过上限 %d", len(in), maxNewsItems)
	}
	out := make([]ds.NewsItem, 0, len(in))
	seen := map[string]bool{}
	for i, w := range in {
		id := strings.TrimSpace(cleanText(w.ID))
		if id == "" {
			return nil, fmt.Errorf("第 %d 条缺少 id", i+1)
		}
		id = source + ":" + truncate(id, 200)
		if seen[id] {
			continue
		}
		seen[id] = true
		ts := w.TS
		if ts > 0 && ts < 1e12 { // 秒级时间戳按秒换算
			ts *= 1000
		}
		if ts <= 0 {
			return nil, fmt.Errorf("第 %d 条的 ts 不合法", i+1)
		}
		item := ds.NewsItem{
			ID: id, Source: source, TS: ts, FirstSeen: now.UnixMilli(),
			Title:      truncate(cleanText(w.Title), maxNewsTitle),
			Content:    truncate(cleanText(w.Content), maxNewsContent),
			URL:        safeHTTPURL(w.URL),
			Importance: min(max(w.Importance, 0), 5),
			Market:     strings.ToLower(truncate(cleanText(w.Market), 8)),
		}
		if item.Title == "" && item.Content == "" {
			return nil, fmt.Errorf("第 %d 条标题与正文都为空", i+1)
		}
		if item.Market == "" {
			item.Market = "cn"
		}
		for _, c := range w.Codes {
			if c = strings.TrimSpace(c); newsCodeRE.MatchString(c) && len(item.Codes) < 50 && !slices.Contains(item.Codes, c) {
				item.Codes = append(item.Codes, c)
			}
		}
		for _, t := range w.Tags {
			if t = truncate(cleanText(t), 40); t != "" && len(item.Tags) < 20 && !slices.Contains(item.Tags, t) {
				item.Tags = append(item.Tags, t)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// cleanText 去掉控制字符并压缩空白（不解释 HTML：前端一律按纯文本渲染）。
func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// safeHTTPURL 只放行 http/https 链接。
func safeHTTPURL(s string) string {
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	if (strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")) && len(s) <= 2000 && !strings.ContainsAny(s, " \t\r\n") {
		return s
	}
	return ""
}
