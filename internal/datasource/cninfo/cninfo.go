// Package cninfo 是巨潮资讯（cninfo.com.cn）沪深北公告查询客户端（P10-A2）。
//
// 接口规范参考 simonlin1212/a-stock-data (Apache-2.0) SKILL.md §7.1「巨潮公告」：
//   - orgId 映射：GET http://www.cninfo.com.cn/new/data/szse_stock.json → {"stockList":[{code, orgId, zwjc}]}，
//     orgId 并非统一 gssx0{code} 格式（如 601318、688017），查不到才回退 gs{sh|sz|bj}0{code}；
//   - 公告检索：POST https://www.cninfo.com.cn/new/hisAnnouncement/query（表单 stock={code},{orgId}、tabName=fulltext、
//     pageSize、pageNum…；Referer https://www.cninfo.com.cn/new/disclosure、Origin https://www.cninfo.com.cn），
//     响应 announcements[]：secCode、secName、announcementId、announcementTitle、announcementTime（Unix 毫秒）、adjunctUrl；
//   - 详情页 https://www.cninfo.com.cn/new/disclosure/detail?annoId={announcementId}；
//     PDF 直链取响应中的 adjunctUrl（finalpage/…PDF）拼 https://static.cninfo.com.cn/。
//
// 2026-12-06 本机单次探活：个股（600519）与 stock 为空的全市场最新查询均返回 HTTP 200，orgId 映射表约 590KB。
// 标题含高亮 HTML 标签，统一转纯文本；外链只允许 http/https。
package cninfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
)

const (
	orgMapURL  = "http://www.cninfo.com.cn/new/data/szse_stock.json"
	queryURL   = "https://www.cninfo.com.cn/new/hisAnnouncement/query"
	detailURL  = "https://www.cninfo.com.cn/new/disclosure/detail?annoId="
	staticBase = "https://static.cninfo.com.cn/"
)

// Announcement 是一条公告（纯文本）。
type Announcement struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Time     int64  `json:"ts"`   // Unix 毫秒
	Date     string `json:"date"` // YYYY-MM-DD（北京时间）
	URL      string `json:"url"`  // 详情页
	PDFURL   string `json:"pdfUrl,omitempty"`
}

// Client 是串行限速的巨潮客户端。
type Client struct {
	HTTP     *http.Client
	OrgURL   string
	QueryURL string
	Interval time.Duration

	paceMu sync.Mutex
	next   time.Time

	fundMu sync.Mutex
	window fundWindow

	orgMu   sync.Mutex
	orgs    map[string]string
	orgAt   time.Time
	orgFail time.Time
}

func New(c *http.Client) *Client {
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	return &Client{HTTP: c, OrgURL: orgMapURL, QueryURL: queryURL, Interval: 1200 * time.Millisecond}
}

// pace 串行限速：两次请求之间至少 Interval。
func (c *Client) pace(ctx context.Context) error {
	c.paceMu.Lock()
	now := time.Now()
	wait := c.next.Sub(now)
	if wait < 0 {
		wait = 0
	}
	c.next = now.Add(wait + c.Interval)
	c.paceMu.Unlock()
	if wait == 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var codeRe = regexp.MustCompile(`^[0-9]{6}$`)

// OrgID 返回代码对应的巨潮 orgId；映射表 24 小时缓存，拉取失败 30 分钟内不重试并回退老格式。
func (c *Client) OrgID(ctx context.Context, code string) string {
	c.orgMu.Lock()
	defer c.orgMu.Unlock()
	fresh := c.orgs != nil && time.Since(c.orgAt) < 24*time.Hour
	if !fresh && time.Since(c.orgFail) > 30*time.Minute {
		if m, err := c.loadOrgMap(ctx); err == nil {
			c.orgs, c.orgAt = m, time.Now()
		} else {
			c.orgFail = time.Now()
		}
	}
	if org := c.orgs[code]; org != "" {
		return org
	}
	return fallbackOrgID(code)
}

func fallbackOrgID(code string) string {
	prefix := ds.MarketPrefix(code)
	if ds.IsBeijingShare(code) {
		prefix = "bj"
	}
	if prefix == "" {
		prefix = "sz"
	}
	return "gs" + prefix + "0" + code
}

func (c *Client) loadOrgMap(ctx context.Context) (map[string]string, error) {
	if err := c.pace(ctx); err != nil {
		return nil, err
	}
	body, err := ds.GetBodyOnce(ctx, c.HTTP, c.OrgURL, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	return ParseOrgMap(body)
}

// ParseOrgMap 解析 szse_stock.json。
func ParseOrgMap(body []byte) (map[string]string, error) {
	var resp struct {
		StockList []struct {
			Code  string `json:"code"`
			OrgID string `json:"orgId"`
		} `json:"stockList"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("cninfo orgId 映射表不是 JSON: %w", err)
	}
	if len(resp.StockList) == 0 {
		return nil, errors.New("cninfo orgId 映射表为空")
	}
	out := make(map[string]string, len(resp.StockList))
	for _, s := range resp.StockList {
		if codeRe.MatchString(s.Code) && s.OrgID != "" {
			out[s.Code] = s.OrgID
		}
	}
	return out, nil
}

// Announcements 查询个股最近公告（按时间倒序）。
func (c *Client) Announcements(ctx context.Context, code string, pageSize int) ([]Announcement, error) {
	if !codeRe.MatchString(code) {
		return nil, fmt.Errorf("cninfo: 非法代码 %q", code)
	}
	return c.query(ctx, code+","+c.OrgID(ctx, code), pageSize)
}

// Latest 查询沪深北全市场最新公告。
func (c *Client) Latest(ctx context.Context, pageSize int) ([]Announcement, error) {
	return c.query(ctx, "", pageSize)
}

func (c *Client) query(ctx context.Context, stock string, pageSize int) ([]Announcement, error) {
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 30
	}
	form := url.Values{
		"stock": {stock}, "tabName": {"fulltext"}, "pageSize": {strconv.Itoa(pageSize)}, "pageNum": {"1"},
		"column": {""}, "category": {""}, "plate": {""}, "seDate": {""}, "searchkey": {""}, "secid": {""},
		"sortName": {""}, "sortType": {""}, "isHLtitle": {"true"},
	}
	return c.queryForm(ctx, form)
}

func (c *Client) queryForm(ctx context.Context, form url.Values) ([]Announcement, error) {
	if err := c.pace(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.QueryURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ds.UserAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://www.cninfo.com.cn/new/disclosure")
	req.Header.Set("Origin", "https://www.cninfo.com.cn")
	started := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			ds.RecordSourceHealth(c.QueryURL, 0, time.Since(started), true)
		}
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		ds.RecordSourceHealth(c.QueryURL, resp.StatusCode, time.Since(started), true)
		if err == nil {
			err = &ds.HTTPError{Status: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
		}
		return nil, fmt.Errorf("cninfo: %w", err)
	}
	items, err := ParseQuery(body)
	ds.RecordSourceHealth(c.QueryURL, resp.StatusCode, time.Since(started), err != nil)
	return items, err
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// PlainText 去 HTML 标签、反转义并压缩空白。
func PlainText(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

// ParseQuery 解析 hisAnnouncement/query 响应。announcements 缺失（null）视为无公告。
func ParseQuery(body []byte) ([]Announcement, error) {
	var resp struct {
		Announcements json.RawMessage `json:"announcements"`
		Total         *int            `json:"totalAnnouncement"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("cninfo: 响应不是 JSON（可能是错误页）: %w", err)
	}
	if resp.Total == nil {
		return nil, errors.New("cninfo: 缺少 totalAnnouncement，格式可能已变")
	}
	var rows []struct {
		SecCode   string          `json:"secCode"`
		SecName   string          `json:"secName"`
		ID        json.RawMessage `json:"announcementId"`
		Title     string          `json:"announcementTitle"`
		Time      json.Number     `json:"announcementTime"`
		Adjunct   string          `json:"adjunctUrl"`
		TypeName  *string         `json:"announcementTypeName"`
		ShortName string          `json:"tileSecName"`
	}
	if len(resp.Announcements) > 0 && string(resp.Announcements) != "null" {
		if err := json.Unmarshal(resp.Announcements, &rows); err != nil {
			return nil, fmt.Errorf("cninfo: announcements 不是对象列表: %w", err)
		}
	}
	out := make([]Announcement, 0, len(rows))
	for _, r := range rows {
		id := strings.Trim(string(r.ID), `"`)
		if id == "" || id == "null" || !codeRe.MatchString(r.SecCode) {
			continue
		}
		ms, _ := r.Time.Int64()
		title := PlainText(r.Title)
		if title == "" {
			continue
		}
		a := Announcement{ID: id, Code: r.SecCode, Name: PlainText(r.SecName), Title: title, Time: ms,
			URL: SafeURL(detailURL + url.QueryEscape(id))}
		if ms > 0 {
			a.Date = time.UnixMilli(ms).In(ds.Shanghai).Format(time.DateOnly)
		}
		if adj := strings.TrimLeft(strings.TrimSpace(r.Adjunct), "/"); adj != "" && !strings.Contains(adj, "..") && strings.HasPrefix(strings.ToLower(adj), "finalpage/") {
			a.PDFURL = SafeURL(staticBase + adj)
		}
		if r.TypeName != nil && strings.TrimSpace(*r.TypeName) != "" {
			a.Category = PlainText(*r.TypeName)
		} else {
			a.Category = Classify(title)
		}
		out = append(out, a)
	}
	return out, nil
}

// SafeURL 只放行 http/https 绝对地址。
func SafeURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

var categoryRules = []struct{ cat, kw string }{
	{"业绩预告", "业绩预告|业绩快报|预盈|预亏"},
	{"定期报告", "年度报告|半年度报告|季度报告|年报|季报"},
	{"分红送转", "分红|派息|权益分派|送股|转增"},
	{"增减持", "增持|减持"},
	{"回购", "回购"},
	{"解禁", "解除限售|解禁|上市流通"},
	{"风险提示", "风险提示|退市|立案|处罚|问询|监管|警示|ST"},
	{"重大事项", "重大|合同|中标|收购|重组|出售|投资"},
	{"股东大会", "股东大会|股东会"},
	{"董事会", "董事会|监事会"},
	{"投资者关系", "投资者关系|调研|业绩说明会"},
}

var categoryRes = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(categoryRules))
	for i, r := range categoryRules {
		out[i] = regexp.MustCompile(r.kw)
	}
	return out
}()

// Classify 按标题关键词给出公告分类（本地规则，接口未返回分类名时使用）。
func Classify(title string) string {
	for i, re := range categoryRes {
		if re.MatchString(title) {
			return categoryRules[i].cat
		}
	}
	return "其他"
}
