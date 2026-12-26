package news

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
)

type Source struct {
	name     string
	endpoint string
	client   *http.Client
	interval time.Duration
	headers  http.Header
	mu       sync.Mutex
	last     time.Time
}

var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

func NewBuiltin(client *http.Client) []ds.NewsSource {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	common := http.Header{"User-Agent": []string{"Mozilla/5.0"}, "Accept": []string{"application/json"}}
	return []ds.NewsSource{
		&Source{name: "eastmoney_101", endpoint: "https://np-weblist.eastmoney.com/comm/web/getFastNewsList?biz=web_724&client=web&fastColumn=101&sortEnd=0&pageSize=20&req_trace=00000000000000000000000000000001", client: client, interval: 20 * time.Second, headers: common},
		&Source{name: "eastmoney_102", endpoint: "https://np-weblist.eastmoney.com/comm/web/getFastNewsList?biz=web_724&client=web&fastColumn=102&sortEnd=0&pageSize=20&req_trace=00000000000000000000000000000001", client: client, interval: 20 * time.Second, headers: common},
		&Source{name: "sina_724", endpoint: "https://zhibo.sina.com.cn/api/zhibo/feed?zhibo_id=152", client: client, interval: 20 * time.Second, headers: common},
		&Source{name: "wallstreetcn", endpoint: "https://api-one-wscn.awtmt.com/apiv1/content/lives?channel=global-channel", client: client, interval: 20 * time.Second, headers: common},
		&Source{name: "ths_724", endpoint: "https://news.10jqka.com.cn/tapp/news/push/stock/", client: client, interval: 20 * time.Second, headers: http.Header{"User-Agent": []string{ds.UserAgent}, "Accept": []string{"application/json"}, "Referer": []string{"https://news.10jqka.com.cn/"}}},
		&Source{name: "jin10", endpoint: "https://flash-api.jin10.com/get_flash_list", client: client, interval: 90 * time.Second, headers: http.Header{"User-Agent": []string{"Mozilla/5.0"}, "Accept": []string{"application/json"}, "Referer": []string{"https://www.jin10.com/"}, "x-app-id": []string{"bVBF4FyRTn5NJF5n"}, "x-version": []string{"1.0.0"}}},
		&Source{name: "eastmoney_notice", endpoint: "https://np-anotice-stock.eastmoney.com/api/security/ann?sr=-1&page_size=50&page_index=1&ann_type=A&client_source=web&f_node=0&s_node=0", client: client, interval: 90 * time.Second, headers: common},
		&Source{name: "okx_announce", endpoint: "https://www.okx.com/api/v5/support/announcements?locale=zh-CN&page=1&limit=20", client: client, interval: 90 * time.Second, headers: common},
		&Source{name: "coindesk_rss", endpoint: "https://www.coindesk.com/arc/outboundfeeds/rss/", client: client, interval: 60 * time.Second, headers: http.Header{"User-Agent": []string{"Mozilla/5.0"}, "Accept": []string{"application/rss+xml,application/xml"}}},
		&Source{name: "cointelegraph_rss", endpoint: "https://cointelegraph.com/rss", client: client, interval: 60 * time.Second, headers: http.Header{"User-Agent": []string{"Mozilla/5.0"}, "Accept": []string{"application/rss+xml,application/xml"}}},
		newCLS(client),          // P10-A2 财联社电报（本地签名，零 Key）
		newCninfoNotice(client), // P10-A2 巨潮全市场公告（默认关闭，补充源）
	}
}

func (s *Source) Name() string { return s.name }

func (s *Source) Fetch(ctx context.Context, cursor string) ([]ds.NewsItem, string, error) {
	s.mu.Lock()
	wait := s.interval - time.Since(s.last)
	s.mu.Unlock()
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, cursor, ctx.Err()
		case <-timer.C:
		}
	}
	u, err := url.Parse(s.endpoint)
	if err != nil {
		return nil, cursor, err
	}
	if cursor != "" && (s.name == "eastmoney_101" || s.name == "eastmoney_102") {
		q := u.Query()
		q.Set("sortEnd", cursor)
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, cursor, err
	}
	for k, values := range s.headers {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	started := time.Now()
	resp, err := s.client.Do(req)
	s.mu.Lock()
	s.last = time.Now()
	s.mu.Unlock()
	if err != nil {
		s.recordHealth(ctx, req.URL.String(), 0, started, true)
		return nil, cursor, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		s.recordHealth(ctx, req.URL.String(), resp.StatusCode, started, true)
		return nil, cursor, fmt.Errorf("news source %s: %w", s.name, &ds.HTTPError{Status: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		s.recordHealth(ctx, req.URL.String(), resp.StatusCode, started, true)
		return nil, cursor, err
	}
	var items []ds.NewsItem
	next := cursor
	if strings.HasSuffix(s.name, "_rss") {
		items, next, err = parseRSS(s.name, body)
	} else {
		items, next, err = parseJSON(s.name, body)
	}
	// 200 但解析失败通常意味着接口改版，同样计为失败。
	s.recordHealth(ctx, req.URL.String(), resp.StatusCode, started, err != nil)
	return items, next, err
}

// recordHealth 把新闻源请求计入 /api/data/source-health（按主机聚合）。
// 调用方取消（停机、关闭新闻采集）不代表源异常，不计入。
func (s *Source) recordHealth(ctx context.Context, rawURL string, status int, started time.Time, failed bool) {
	if failed && ctx.Err() != nil {
		return
	}
	ds.RecordSourceHealth(rawURL, status, time.Since(started), failed)
}

func parseJSON(source string, body []byte) ([]ds.NewsItem, string, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, "", err
	}
	code := intValueFromAny(root, "code")
	if (source == "eastmoney_101" || source == "eastmoney_102") && code != 0 && code != 1 {
		return nil, "", fmt.Errorf("news source %s: business code %d", source, code)
	}
	if m, ok := root.(map[string]any); ok {
		if data, exists := m["data"]; exists && data == nil {
			return nil, "", fmt.Errorf("news source %s: empty data", source)
		}
		if success, exists := m["success"].(bool); exists && !success {
			return nil, "", fmt.Errorf("news source %s: business failure", source)
		}
	}
	items := []ds.NewsItem{}
	seen := map[string]bool{}
	var next string
	if source == "eastmoney_101" || source == "eastmoney_102" {
		if data, ok := nestedValue(root, "data").(map[string]any); ok {
			next = stringValue(data, "sortEnd")
		}
	}
	for _, m := range newsMaps(source, root) {
		fields := m
		if source == "jin10" {
			if nested, ok := m["data"].(map[string]any); ok {
				fields = make(map[string]any, len(m)+len(nested))
				for key, value := range m {
					fields[key] = value
				}
				for key, value := range nested {
					fields[key] = value
				}
			}
		}
		if source == "eastmoney_101" || source == "eastmoney_102" {
			if v, ok := fields["sortEnd"].(string); ok && v != "" {
				next = v
			}
		}
		id := stringValue(fields, "id", "code", "art_code", "objectID", "seq", "guid")
		title := stringValue(fields, "title", "title_ch", "subject", "rich_text", "content_text")
		if source == "jin10" && title == "" {
			title = stringValue(fields, "vip_title", "content")
		}
		if title == "" {
			continue
		}
		content := stringValue(fields, "summary", "digest", "content_text", "content", "rich_text", "short")
		if source == "jin10" && boolValue(fields, "lock") {
			continue
		}
		if id == "" {
			id = title
		}
		id = source + ":" + id
		if seen[id] {
			continue
		}
		seen[id] = true
		firstSeen := time.Now().UnixMilli()
		timestamp := stringValue(fields, "showTime", "display_time", "create_time", "ctime", "pTime", "businessPTime", "notice_date", "eiTime", "time")
		if source == "eastmoney_notice" {
			timestamp = stringValue(fields, "display_time", "eiTime", "notice_date")
		}
		item := ds.NewsItem{ID: id, Source: source, Title: cleanText(title), Content: cleanText(content), URL: safeURL(stringValue(fields, "url", "link", "docurl")), TS: parseTimestamp(timestamp), Market: marketForSource(source), FirstSeen: firstSeen}
		// 新浪 7×24 等没有标题字段的快讯整段正文是“【标题】正文”：标题只留【】里的部分（跨源合并同一事件靠它），
		// 正文保留全文。
		if head := ds.NewsHeadline(item.Title); head != "" {
			if item.Content == "" {
				item.Content = item.Title
			}
			item.Title = head
		}
		item.Codes = extractCodes(fields)
		if source == "eastmoney_notice" && item.URL == "" && len(item.Codes) > 0 {
			if artCode := stringValue(m, "art_code"); artCode != "" {
				item.URL = "https://data.eastmoney.com/notices/detail/" + item.Codes[0] + "/" + artCode + ".html"
			}
		}
		if item.TS == 0 {
			item.TS = item.FirstSeen
		}
		item.Importance, item.Tags = sourceImportance(source, fields, item.Tags)
		if source == "eastmoney_notice" || source == "okx_announce" {
			item.Tags = unique(append(item.Tags, "announcement"))
		}
		items = append(items, item)
	}
	return items, next, nil
}

func newsMaps(source string, root any) []map[string]any {
	var value any
	switch source {
	case "eastmoney_101", "eastmoney_102":
		value = nestedValue(root, "data", "fastNewsList")
	case "wallstreetcn":
		value = nestedValue(root, "data", "items")
	case "sina_724":
		value = nestedValue(root, "result", "data", "feed", "list")
	case "ths_724":
		value = nestedValue(root, "data", "list")
	case "eastmoney_notice":
		value = nestedValue(root, "data", "list")
	case "okx_announce":
		data, ok := nestedValue(root, "data").([]any)
		if !ok {
			break
		}
		out := make([]map[string]any, 0)
		for _, entry := range data {
			group, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			details, ok := group["details"].([]any)
			if !ok {
				continue
			}
			for _, detail := range details {
				if item, ok := detail.(map[string]any); ok {
					out = append(out, item)
				}
			}
		}
		return out
	case "jin10":
		value = nestedValue(root, "data")
	}
	if value == nil {
		return nil
	}
	if list, ok := value.([]any); ok {
		out := make([]map[string]any, 0, len(list))
		for _, entry := range list {
			if m, ok := entry.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func nestedValue(root any, path ...string) any {
	v := root
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}

type rssDoc struct {
	Items []struct {
		GUID        string `xml:"guid"`
		Title       string `xml:"title"`
		Description string `xml:"description"`
		Link        string `xml:"link"`
		PubDate     string `xml:"pubDate"`
	} `xml:"channel>item"`
}

func parseRSS(source string, body []byte) ([]ds.NewsItem, string, error) {
	var doc rssDoc
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, "", err
	}
	out := make([]ds.NewsItem, 0, len(doc.Items))
	for _, it := range doc.Items {
		id := it.GUID
		if id == "" {
			id = it.Link
		}
		firstSeen := time.Now().UnixMilli()
		ts := parseRSSDate(it.PubDate)
		if ts == 0 {
			ts = firstSeen
		}
		out = append(out, ds.NewsItem{ID: source + ":" + id, Source: source, TS: ts, Title: cleanText(it.Title), Content: cleanText(it.Description), URL: safeURL(it.Link), Market: "crypto", FirstSeen: firstSeen})
	}
	return out, "", nil
}

func stringValue(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case string:
				if x != "" {
					return x
				}
			case float64:
				return strconv.FormatInt(int64(x), 10)
			}
		}
	}
	return ""
}
func boolValue(m map[string]any, k string) bool { v, ok := m[k].(bool); return ok && v }
func parseTimestamp(v string) int64 {
	if v == "" {
		return 0
	}
	if len(v) >= len("2006-01-02 15:04:05:000") && strings.Count(v, ":") == 3 {
		if i := strings.LastIndexByte(v, ':'); i > 0 {
			v = v[:i] + "." + v[i+1:]
		}
	}
	if n, e := strconv.ParseInt(v, 10, 64); e == nil {
		if n < 1e12 {
			return n * 1000
		}
		return n
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, layout := range []string{"2006-01-02 15:04:05.000", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, e := time.ParseInLocation(layout, v, loc); e == nil {
			return t.UnixMilli()
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05Z07:00", time.RFC1123Z, time.RFC1123} {
		if t, e := time.Parse(layout, v); e == nil {
			return t.UnixMilli()
		}
	}
	if t, e := mail.ParseDate(v); e == nil {
		return t.UnixMilli()
	}
	return 0
}

func parseRSSDate(v string) int64 {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UnixMilli()
		}
	}
	if t, err := mail.ParseDate(v); err == nil {
		return t.UnixMilli()
	}
	return 0
}
func marketForSource(source string) string {
	if strings.Contains(source, "okx") || strings.HasSuffix(source, "_rss") {
		return "crypto"
	}
	if source == "wallstreetcn" {
		return "global"
	}
	return "cn"
}

var codePattern = regexp.MustCompile(`(?i)(?:[\(（]([0-9]{6})(?:\.(?:SH|SZ|BJ))?[\)）]|\b([0-9]{6})\.(?:SH|SZ|BJ)\b)`)

func extractCodes(m map[string]any) []string {
	out := []string{}
	add := func(raw string) {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
			part = strings.TrimSpace(part)
			if len(part) == 6 && allDigits(part) {
				out = append(out, normalizeCode(part, ""))
			} else if strings.Contains(part, ".") {
				p := strings.SplitN(part, ".", 2)
				if len(p) == 2 && p[0] != "90" {
					// “600418.SH”这类后缀写法拆出来是空串：不收空代码（空串会让跨源聚类误判为“代码不相交”）。
					if code := normalizeCode(p[1], p[0]); code != "" {
						out = append(out, code)
					}
				}
			}
		}
	}
	addStockList := func(raw string) {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
			pieces := strings.SplitN(strings.TrimSpace(part), ".", 2)
			if len(pieces) == 2 && (pieces[0] == "0" || pieces[0] == "1") {
				if pieces[0] == "1" && strings.HasPrefix(pieces[1], "0") {
					continue
				}
				if code := normalizeCode(pieces[1], pieces[0]); code != "" {
					out = append(out, code)
				}
			}
		}
	}
	if v, ok := m["stockList"]; ok {
		switch x := v.(type) {
		case string:
			addStockList(x)
		case []any:
			for _, z := range x {
				if text, ok := z.(string); ok {
					addStockList(text)
				}
			}
		}
	}
	for _, k := range []string{"stock_code", "stock", "codes"} {
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case string:
				add(x)
			case []any:
				for _, z := range x {
					switch z := z.(type) {
					case string:
						add(z)
					case map[string]any:
						if code := stringValue(z, "stockCode", "stock_code", "code"); code != "" {
							add(code)
						}
					}
				}
			}
		}
	}
	for _, k := range []string{"content", "summary", "digest", "rich_text", "title"} {
		if s, ok := m[k].(string); ok {
			for _, match := range codePattern.FindAllStringSubmatch(s, -1) {
				for _, code := range match[1:] {
					if code != "" {
						add(code)
						break
					}
				}
			}
		}
	}
	return unique(out)
}
func normalizeCode(code, prefix string) string {
	if len(code) != 6 || !allDigits(code) {
		return ""
	}
	if prefix != "" && prefix != "0" && prefix != "1" {
		return ""
	}
	return code
}
func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func unique(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
func safeURL(s string) string {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return s
	}
	return ""
}
func cleanText(s string) string {
	s = html.UnescapeString(s)
	s = htmlTagPattern.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func sourceImportance(source string, m map[string]any, tags []string) (int, []string) {
	score := 0
	add := func(reason string, points int) { score += points; tags = append(tags, "source:"+reason) }
	if source == "wallstreetcn" {
		v := intValue(m, "score", "importance")
		if v >= 3 {
			add("wallstreetcn_score_3", 3)
		} else if v == 2 {
			add("wallstreetcn_score_2", 2)
		}
	}
	if source == "ths_724" && (intValue(m, "color") >= 2 || intValue(m, "import") >= 3) {
		add("ths_color", 1)
	}
	if source == "jin10" && intValue(m, "important") > 0 {
		add("jin10_important", 1)
	}
	if source == "eastmoney_102" && intValue(m, "titleColor") >= 3 {
		add("eastmoney_title_color", 1)
	}
	return score, unique(tags)
}

func intValueFromAny(root any, key string) int {
	if m, ok := root.(map[string]any); ok {
		return intValue(m, key)
	}
	return 0
}

func intValue(m map[string]any, keys ...string) int {
	for _, key := range keys {
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case string:
			n, _ := strconv.Atoi(v)
			if n != 0 {
				return n
			}
		}
	}
	return 0
}
