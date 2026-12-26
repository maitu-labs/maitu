package news

// 财联社电报（cls_telegraph，P10-A2）。
//
// 接口与签名算法参考 simonlin1212/a-stock-data (Apache-2.0) SKILL.md §5.2「财联社快讯（v1 API + 本地签名）」：
//
//	GET https://www.cls.cn/v1/roll/get_roll_list?{按 key 字典序拼接的 query}&sign={md5(sha1(query))}
//	params: appName=CailianpressWeb os=web sv=7.7.5 last_time= refresh_type=1 rn=N；Referer https://www.cls.cn/
//	响应 {"errno":0,"data":{"roll_data":[{id, ctime(秒), title, brief, content, level, shareurl, stock_list, subjects}]}}
//
// 签名纯本地计算、零 API Key。2026-12-06 本机单次探活 errno=0、返回 20 条。

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
)

const (
	clsName     = "cls_telegraph"
	clsEndpoint = "https://www.cls.cn/v1/roll/get_roll_list"
)

type clsSource struct {
	client   *http.Client
	endpoint string
	rn       int
	interval time.Duration
	mu       sync.Mutex
	last     time.Time
}

func newCLS(client *http.Client) *clsSource {
	return &clsSource{client: client, endpoint: clsEndpoint, rn: 30, interval: 60 * time.Second}
}

func (s *clsSource) Name() string { return clsName }

// clsSignedQuery 按参考实现拼接字典序 query 并计算 sign = md5(sha1(query))。
func clsSignedQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+params[k])
	}
	qs := strings.Join(parts, "&")
	sha := sha1.Sum([]byte(qs))
	sum := md5.Sum([]byte(hex.EncodeToString(sha[:])))
	return qs + "&sign=" + hex.EncodeToString(sum[:])
}

func (s *clsSource) Fetch(ctx context.Context, cursor string) ([]ds.NewsItem, string, error) {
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
	params := map[string]string{"appName": "CailianpressWeb", "os": "web", "sv": "7.7.5", "last_time": "", "refresh_type": "1", "rn": strconv.Itoa(s.rn)}
	u := s.endpoint + "?" + clsSignedQuery(params)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, cursor, err
	}
	req.Header.Set("User-Agent", ds.UserAgent)
	req.Header.Set("Referer", "https://www.cls.cn/")
	req.Header.Set("Accept", "application/json")
	started := time.Now()
	resp, err := s.client.Do(req)
	s.mu.Lock()
	s.last = time.Now()
	s.mu.Unlock()
	if err != nil {
		recordNewsHealth(ctx, u, 0, started, true)
		return nil, cursor, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		recordNewsHealth(ctx, u, resp.StatusCode, started, true)
		return nil, cursor, fmt.Errorf("news source %s: %w", clsName, &ds.HTTPError{Status: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		recordNewsHealth(ctx, u, resp.StatusCode, started, true)
		return nil, cursor, err
	}
	items, err := parseCLS(body, time.Now())
	recordNewsHealth(ctx, u, resp.StatusCode, started, err != nil)
	return items, cursor, err
}

func recordNewsHealth(ctx context.Context, rawURL string, status int, started time.Time, failed bool) {
	if failed && ctx.Err() != nil {
		return
	}
	ds.RecordSourceHealth(rawURL, status, time.Since(started), failed)
}

var (
	clsBracketTitle = regexp.MustCompile(`^【([^】]{2,80})】`)
	clsPrefixedCode = regexp.MustCompile(`(?i)^(sh|sz)([0-9]{6})$`)
)

// parseCLS 解析电报列表：errno≠0 或 roll_data 结构异常视为接口改版（报错，不当作空结果）。
func parseCLS(body []byte, now time.Time) ([]ds.NewsItem, error) {
	var resp struct {
		Errno *int   `json:"errno"`
		Msg   string `json:"msg"`
		Data  *struct {
			RollData json.RawMessage `json:"roll_data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("news source %s: 响应不是 JSON: %w", clsName, err)
	}
	if resp.Errno == nil || *resp.Errno != 0 {
		return nil, fmt.Errorf("news source %s: errno=%v %s", clsName, resp.Errno, resp.Msg)
	}
	if resp.Data == nil {
		return nil, fmt.Errorf("news source %s: empty data", clsName)
	}
	var rows []map[string]any
	if len(resp.Data.RollData) > 0 && string(resp.Data.RollData) != "null" {
		if err := json.Unmarshal(resp.Data.RollData, &rows); err != nil {
			return nil, fmt.Errorf("news source %s: roll_data 不是对象列表: %w", clsName, err)
		}
	}
	items := make([]ds.NewsItem, 0, len(rows))
	seen := map[string]bool{}
	for _, m := range rows {
		id := stringValue(m, "id")
		content := cleanText(stringValue(m, "content", "brief"))
		title := cleanText(stringValue(m, "title"))
		if title == "" {
			if mm := clsBracketTitle.FindStringSubmatch(content); mm != nil {
				title = mm[1]
			} else {
				title = truncateRunes(content, 60)
			}
		}
		if title == "" {
			continue
		}
		if id == "" {
			id = title
		}
		id = clsName + ":" + id
		if seen[id] {
			continue
		}
		seen[id] = true
		item := ds.NewsItem{ID: id, Source: clsName, Title: title, Content: content, URL: safeURL(stringValue(m, "shareurl")),
			TS: parseTimestamp(stringValue(m, "ctime")), Market: "cn", FirstSeen: now.UnixMilli()}
		if item.TS == 0 {
			item.TS = item.FirstSeen
		}
		item.Codes = unique(append(clsStockCodes(m["stock_list"]), extractCodes(map[string]any{"content": content, "title": title})...))
		item.Importance, item.Tags = clsImportance(stringValue(m, "level"))
		items = append(items, item)
	}
	return items, nil
}

// clsStockCodes 从 stock_list 中提取 sh/sz 前缀的 6 位代码（字段名不固定，按值匹配）。
func clsStockCodes(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		obj, ok := x.(map[string]any)
		if !ok {
			continue
		}
		for _, val := range obj {
			s, ok := val.(string)
			if !ok {
				continue
			}
			if m := clsPrefixedCode.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
				out = append(out, m[2])
				break
			}
		}
	}
	return out
}

// clsImportance：财联社电报 level A/B 为加红 / 重要（C 为普通），按源侧提示加分。
func clsImportance(level string) (int, []string) {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "A":
		return 2, []string{"source:cls_level_a"}
	case "B":
		return 1, []string{"source:cls_level_b"}
	}
	return 0, nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
