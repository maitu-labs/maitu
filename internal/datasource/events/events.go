// Package events 抓取 A 股事件驱动数据（业绩预告、限售解禁、股东增减持、股票回购、机构调研，P10-A2）。
//
// 接口规范参考 simonlin1212/a-stock-data (Apache-2.0) SKILL.md：
//   - 东财数据中心 GET https://datacenter-web.eastmoney.com/api/data/v1/get
//     （reportName / columns=ALL / filter / pageNumber / pageSize / sortColumns / sortTypes / source=WEB / client=WEB）；
//   - 严格分页（§「V3.9.0 共用 helper」_em_datacenter_strict）：code=0 取数据，第 1 页 9201 视为确实没有，
//     其他错误码、缺分页信息、翻页中总数变化、非末页不满页、最终条数与 count 不符均报错，不把部分结果当完整结果；
//   - 报表与排序（§14 事件驱动、§3.6 限售解禁）：
//     业绩预告 RPT_PUBLIC_OP_NEWPREDICT（NOTICE_DATE,SECURITY_CODE,REPORT_DATE,PREDICT_FINANCE_CODE / -1,1,-1,1）、
//     限售解禁 RPT_LIFT_STAGE（FREE_DATE 区间）、股东增减持 RPT_SHARE_HOLDER_INCREASE（NOTICE_DATE,SECURITY_CODE,HOLDER_NAME,START_DATE,END_DATE）、
//     股票回购 RPTA_WEB_GETHGLIST_NEW（UPD,DIM_SCODE,REPURCODE / -1,1,1；代码字段 DIM_SCODE）、
//     机构调研 RPT_ORG_SURVEYNEW（(IS_SOURCE="1")(NUMBERNEW="1")，NOTICE_DATE,SECURITY_CODE,RECEIVE_START_DATE / -1,1,-1）；
//   - 东财防封铁律：串行、两次请求间隔 ≥1s + 随机抖动、带浏览器 UA；被拒（403/429/501）后熔断 10 分钟。
//
// 2026-12-06 本机单次探活：5 张报表均 HTTP 200、code=0。所有标题在后端拼成纯文本。
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

const datacenterURL = "https://datacenter-web.eastmoney.com/api/data/v1/get"

// Kind 是事件类型（写入 corporate_event.event_type）。
type Kind string

const (
	KindAppointment Kind = "appointment"
	KindForecast    Kind = "earnings_forecast"
	KindLockup      Kind = "lockup"
	KindHolder      Kind = "holder_trade"
	KindBuyback     Kind = "buyback"
	KindSurvey      Kind = "institution_survey"
)

// AllKinds 按同步顺序列出全部事件类型。
var AllKinds = []Kind{KindForecast, KindLockup, KindHolder, KindBuyback, KindSurvey, KindAppointment}

// Label 返回事件类型中文名。
func (k Kind) Label() string {
	switch k {
	case KindAppointment:
		return "财报预约"
	case KindForecast:
		return "业绩预告"
	case KindLockup:
		return "限售解禁"
	case KindHolder:
		return "股东增减持"
	case KindBuyback:
		return "股票回购"
	case KindSurvey:
		return "机构调研"
	}
	return string(k)
}

// ParseKind 校验事件类型。
func ParseKind(s string) (Kind, bool) {
	for _, k := range AllKinds {
		if string(k) == s {
			return k, true
		}
	}
	return "", false
}

// Event 是归一化后的事件（纯文本）。
type Event struct {
	Appointment *Appointment `json:"-"`
	Kind        Kind         `json:"kind"`
	Code        string       `json:"code"`
	Name        string       `json:"name"`
	Date        string       `json:"date"` // YYYY-MM-DD
	Title       string       `json:"title"`
}

// Query 是一次抓取的时间窗与上限。From/To 为 YYYY-MM-DD（To 可空）；Code 可空（全市场）。
type Query struct {
	Period string   // 仅财报预约复查使用
	Codes  []string // 仅财报预约的批量代码过滤
	From   string
	To     string
	Code   string
	Limit  int
}

// Client 是东财数据中心客户端；限速与熔断使用进程级共享的 ds.Eastmoney（与研报等东财接口共用）。
type Client struct {
	HTTP    *http.Client
	BaseURL string
	Pacer   *ds.Pacer
}

func New(c *http.Client) *Client {
	if c == nil {
		c = &http.Client{Timeout: 25 * time.Second}
	}
	return &Client{HTTP: c, BaseURL: datacenterURL, Pacer: ds.Eastmoney}
}

func (c *Client) pacer() *ds.Pacer {
	if c.Pacer == nil {
		return ds.Eastmoney
	}
	return c.Pacer
}

type spec struct {
	report    string
	sortCols  string
	sortTypes string
	codeField string
	dateField string // 本地复核的日期字段
	filter    func(q Query) string
}

var specs = map[Kind]spec{
	KindAppointment: {report: "RPT_PUBLIC_BS_APPOIN", sortCols: "APPOINT_PUBLISH_DATE,SECURITY_CODE,REPORT_DATE", sortTypes: "1,1,1", codeField: "SECURITY_CODE", dateField: "APPOINT_PUBLISH_DATE", filter: func(q Query) string { return dateRange("APPOINT_PUBLISH_DATE", q) }},
	KindForecast: {report: "RPT_PUBLIC_OP_NEWPREDICT", sortCols: "NOTICE_DATE,SECURITY_CODE,REPORT_DATE,PREDICT_FINANCE_CODE", sortTypes: "-1,1,-1,1",
		codeField: "SECURITY_CODE", dateField: "NOTICE_DATE", filter: func(q Query) string { return dateRange("NOTICE_DATE", q) }},
	KindLockup: {report: "RPT_LIFT_STAGE", sortCols: "FREE_DATE,SECURITY_CODE", sortTypes: "1,1",
		codeField: "SECURITY_CODE", dateField: "FREE_DATE", filter: func(q Query) string { return dateRange("FREE_DATE", q) }},
	KindHolder: {report: "RPT_SHARE_HOLDER_INCREASE", sortCols: "NOTICE_DATE,SECURITY_CODE,HOLDER_NAME,START_DATE,END_DATE", sortTypes: "-1,1,1,1,1",
		codeField: "SECURITY_CODE", dateField: "NOTICE_DATE", filter: func(q Query) string { return dateRange("NOTICE_DATE", q) }},
	KindBuyback: {report: "RPTA_WEB_GETHGLIST_NEW", sortCols: "UPD,DIM_SCODE,REPURCODE", sortTypes: "-1,1,1",
		codeField: "DIM_SCODE", filter: func(Query) string { return "" }}, // 参考实现不按日期筛选，按最新更新倒序取后本地过滤
	KindSurvey: {report: "RPT_ORG_SURVEYNEW", sortCols: "NOTICE_DATE,SECURITY_CODE,RECEIVE_START_DATE", sortTypes: "-1,1,-1",
		codeField: "SECURITY_CODE", dateField: "NOTICE_DATE", filter: func(q Query) string { return `(IS_SOURCE="1")(NUMBERNEW="1")` + dateRange("NOTICE_DATE", q) }},
}

var (
	dayRe  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	codeRe = regexp.MustCompile(`^[0-9]{6}$`)
)

func dateRange(field string, q Query) string {
	out := ""
	if q.From != "" {
		out += fmt.Sprintf("(%s>='%s')", field, q.From)
	}
	if q.To != "" {
		out += fmt.Sprintf("(%s<='%s')", field, q.To)
	}
	return out
}

// Fetch 抓取一类事件并归一化。
func (c *Client) Fetch(ctx context.Context, kind Kind, q Query) ([]Event, error) {
	sp, ok := specs[kind]
	if !ok {
		return nil, fmt.Errorf("未知事件类型 %q", kind)
	}
	for _, d := range []string{q.From, q.To} {
		if d != "" && !dayRe.MatchString(d) {
			return nil, fmt.Errorf("日期须为 YYYY-MM-DD：%q", d)
		}
	}
	if q.From != "" && q.To != "" && q.From > q.To {
		return nil, errors.New("起始日期不能晚于结束日期")
	}
	if q.Code != "" && !codeRe.MatchString(q.Code) {
		return nil, fmt.Errorf("非法代码 %q", q.Code)
	}
	maxLimit := 5000
	if kind == KindAppointment {
		maxLimit = 12000
	}
	if q.Limit <= 0 || q.Limit > maxLimit {
		q.Limit = 500
	}
	filter := sp.filter(q)
	if kind == KindAppointment {
		if q.Period != "" {
			if !dayRe.MatchString(q.Period) || len(q.Codes) == 0 {
				return nil, errors.New("复查财报预约须指定报告期和代码")
			}
			filter += fmt.Sprintf("(REPORT_DATE='%s')", q.Period)
		}
		if len(q.Codes) > 0 {
			for _, code := range q.Codes {
				if !codeRe.MatchString(code) {
					return nil, errors.New("财报预约代码无效")
				}
			}
			filter += `(SECURITY_CODE in ("` + strings.Join(q.Codes, `","`) + `"))`
		}
	}
	if q.Code != "" {
		filter = fmt.Sprintf(`(%s="%s")`, sp.codeField, q.Code) + filter
	}
	rows, err := c.datacenter(ctx, sp.report, filter, sp.sortCols, sp.sortTypes, q.Limit)
	if err != nil {
		return nil, err
	}
	if kind == KindAppointment && len(rows) >= q.Limit {
		return nil, errors.New("财报预约触及上限，未更新")
	}
	// 服务端筛选只是请求：逐行核对代码与日期，接口忽略筛选时报错而不是把别的数据当结果。
	for _, r := range rows {
		if q.Code != "" && str(r[sp.codeField]) != q.Code {
			return nil, fmt.Errorf("东财 %s 请求 %s=%s 却返回 %s，结果不可信", sp.report, sp.codeField, q.Code, str(r[sp.codeField]))
		}
		if sp.dateField != "" {
			d := day(r[sp.dateField])
			if d == "" || (q.From != "" && d < q.From) || (q.To != "" && d > q.To) {
				return nil, fmt.Errorf("东财 %s 请求 %s 在 %s~%s 却返回 %q，结果不可信", sp.report, sp.dateField, q.From, q.To, d)
			}
		}
	}
	return normalize(kind, rows, q)
}

// datacenter 是严格分页查询（参考 _em_datacenter_strict）。
func (c *Client) datacenter(ctx context.Context, report, filter, sortCols, sortTypes string, limit int) ([]map[string]any, error) {
	pageSize := min(limit, 500)
	var out []map[string]any
	firstPages, firstCount := -1, -1
	seen := map[string]bool{}
	for page := 1; ; page++ {
		if err := c.pacer().Wait(ctx); err != nil {
			return nil, err
		}
		params := url.Values{"reportName": {report}, "columns": {"ALL"}, "filter": {filter}, "pageNumber": {strconv.Itoa(page)},
			"pageSize": {strconv.Itoa(pageSize)}, "sortColumns": {sortCols}, "sortTypes": {sortTypes}, "source": {"WEB"}, "client": {"WEB"}}
		base := c.BaseURL
		if base == "" {
			base = datacenterURL
		}
		body, err := ds.GetBodyOnce(ctx, c.HTTP, base+"?"+params.Encode(), nil)
		c.pacer().Observe(err)
		if err != nil {
			return nil, fmt.Errorf("东财 %s 请求失败: %w", report, err)
		}
		var resp struct {
			Code    *int            `json:"code"`
			Message string          `json:"message"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("东财 %s 返回的不是 JSON 对象", report)
		}
		if resp.Code != nil && *resp.Code == 9201 {
			if page == 1 {
				return nil, nil
			}
			return nil, fmt.Errorf("东财 %s 第 %d 页返回「数据为空」，结果不完整", report, page)
		}
		if resp.Code == nil || *resp.Code != 0 || len(resp.Result) == 0 || string(resp.Result) == "null" {
			return nil, fmt.Errorf("东财 %s 返回错误: %v %s", report, resp.Code, resp.Message)
		}
		var result struct {
			Pages *int              `json:"pages"`
			Count *int              `json:"count"`
			Data  []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			return nil, fmt.Errorf("东财 %s 的 result 不是对象", report)
		}
		if result.Pages == nil || result.Count == nil || *result.Pages < 1 || *result.Count < 0 {
			return nil, fmt.Errorf("东财 %s 缺少分页信息", report)
		}
		if firstPages < 0 {
			firstPages, firstCount = *result.Pages, *result.Count
		} else if *result.Pages != firstPages || *result.Count != firstCount {
			return nil, fmt.Errorf("东财 %s 翻页时总页数 / 总条数变化，结果可能错位", report)
		}
		if len(result.Data) == 0 && (page > 1 || firstPages > 1) {
			return nil, fmt.Errorf("东财 %s 第 %d/%d 页是空的，结果不完整", report, page, firstPages)
		}
		if page < firstPages && len(result.Data) != pageSize {
			return nil, fmt.Errorf("东财 %s 第 %d/%d 页只有 %d 条，结果不完整", report, page, firstPages, len(result.Data))
		}
		for _, raw := range result.Data {
			var row map[string]any
			if err := json.Unmarshal(raw, &row); err != nil || row == nil {
				return nil, fmt.Errorf("东财 %s 的 data 不是由对象组成的列表", report)
			}
			key := string(raw)
			if seen[key] {
				return nil, fmt.Errorf("东财 %s 翻页返回了重复行（排序不唯一），结果不完整", report)
			}
			seen[key] = true
			out = append(out, row)
		}
		if len(out) >= limit && firstCount > limit {
			return out[:limit], nil
		}
		if page >= firstPages {
			if len(out) != firstCount {
				return nil, fmt.Errorf("东财 %s 翻页后 %d 条，与总数 %d 不符", report, len(out), firstCount)
			}
			return out, nil
		}
	}
}

func normalize(kind Kind, rows []map[string]any, q Query) ([]Event, error) {
	var out []Event
	switch kind {
	case KindAppointment:
		return appointments(rows, q)
	case KindForecast:
		// 一次预告按指标拆多行：按（代码、公告日、报告期）合并成一条事件，最多列 2 个指标。
		type key struct{ code, notice, report string }
		idx := map[key]int{}
		for _, r := range rows {
			code, notice, report := str(r["SECURITY_CODE"]), day(r["NOTICE_DATE"]), day(r["REPORT_DATE"])
			if !codeRe.MatchString(code) || notice == "" {
				continue
			}
			k := key{code, notice, report}
			part := plain(str(r["PREDICT_FINANCE"]))
			if lo, hi := num(r["ADD_AMP_LOWER"]), num(r["ADD_AMP_UPPER"]); lo != nil || hi != nil {
				part += " 同比 " + pctRange(lo, hi)
			}
			if i, ok := idx[k]; ok {
				if strings.Count(out[i].Title, "；") < 2 && part != "" {
					out[i].Title += "；" + part
				}
				continue
			}
			title := "业绩预告（" + periodLabel(report) + "）：" + plain(str(r["PREDICT_TYPE"]))
			if part != "" {
				title += "；" + part
			}
			idx[k] = len(out)
			out = append(out, Event{Kind: kind, Code: code, Name: plain(str(r["SECURITY_NAME_ABBR"])), Date: notice, Title: title})
		}
	case KindLockup:
		for _, r := range rows {
			code, d := str(r["SECURITY_CODE"]), day(r["FREE_DATE"])
			if _, err := time.Parse(time.DateOnly, d); !codeRe.MatchString(code) || err != nil {
				return nil, errors.New("东财解禁记录的代码或日期无效，未更新")
			}
			title := lockupTitle(r)
			out = append(out, Event{Kind: kind, Code: code, Name: plain(str(r["SECURITY_NAME_ABBR"])), Date: d, Title: title})
		}
	case KindHolder:
		for _, r := range rows {
			code, d, dir := str(r["SECURITY_CODE"]), day(r["NOTICE_DATE"]), plain(str(r["DIRECTION"]))
			if !codeRe.MatchString(code) || d == "" {
				continue
			}
			signed := num(r["CHANGE_NUM_SYMBOL"])
			if signed != nil && (dir == "增持" || dir == "减持") && (*signed < 0) != (dir == "减持") {
				return nil, fmt.Errorf("东财增减持方向与变动股数符号不一致: %s", code)
			}
			title := "股东" + dir + "：" + plain(str(r["HOLDER_NAME"]))
			if signed != nil {
				title += fmt.Sprintf(" %s %s 万股", dir, fmtNum(math.Abs(*signed)))
			}
			// 参考实现注明：AFTER_CHANGE_RATE 实为「本次变动占总股本比例」
			if pct := num(r["AFTER_CHANGE_RATE"]); pct != nil {
				title += fmt.Sprintf("（占总股本 %s%%）", fmtNum(*pct))
			}
			out = append(out, Event{Kind: kind, Code: code, Name: plain(str(r["SECURITY_NAME_ABBR"])), Date: d, Title: title})
		}
	case KindBuyback:
		progress := map[string]string{"001": "董事会预案", "002": "股东大会通过", "003": "股东大会否决", "004": "实施中", "005": "停止实施", "006": "完成实施"}
		for _, r := range rows {
			code, d := str(r["DIM_SCODE"]), day(r["UPDATEDATE"])
			if !codeRe.MatchString(code) || d == "" || (q.From != "" && d < q.From) || (q.To != "" && d > q.To) {
				continue
			}
			stage := progress[str(r["REPURPROGRESS"])]
			if stage == "" {
				stage = "进度未知"
			}
			title := "股票回购（" + stage + "）"
			lo, hi := num(r["REPURAMOUNTLOWER"]), num(r["REPURAMOUNTLIMIT"])
			if lo != nil || hi != nil {
				title += "：计划 " + yiRange(lo, hi) + " 亿元"
			}
			if priceCap := num(r["REPURPRICECAP"]); priceCap != nil && *priceCap > 0 {
				title += fmt.Sprintf("，价格上限 %s 元", fmtNum(*priceCap))
			}
			if done := num(r["REPURAMOUNT"]); done != nil && *done > 0 {
				title += fmt.Sprintf("，已回购 %s 亿元", fmtNum(*done/1e8))
			}
			out = append(out, Event{Kind: kind, Code: code, Name: plain(str(r["SECURITYSHORTNAME"])), Date: d, Title: title})
		}
	case KindSurvey:
		for _, r := range rows {
			code, d := str(r["SECURITY_CODE"]), day(r["NOTICE_DATE"])
			if !codeRe.MatchString(code) || d == "" {
				continue
			}
			title := "机构调研"
			if n := num(r["SUM"]); n != nil {
				title += fmt.Sprintf("：%d 家机构", int(*n))
			}
			if way := plain(str(r["RECEIVE_WAY_EXPLAIN"])); way != "" {
				title += "（" + way + "）"
			}
			out = append(out, Event{Kind: kind, Code: code, Name: plain(str(r["SECURITY_NAME_ABBR"])), Date: d, Title: title})
		}
	}
	return out, nil
}

// 不足一万股按股显示，比例仍用未舍入的数量计算。
func lockupShares(v float64) string {
	unit := " 万股"
	if v > 0 && v < 1 {
		v *= 10000
		unit = " 股"
		if v < 1 {
			return "不足 1 股"
		}
	}
	s := strconv.FormatFloat(math.Round(v), 'f', 0, 64)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s + unit
}

// RPT_LIFT_STAGE 的数量单位为万股。解除限售后仍可能有高管锁定等限制，
// 只有 CURRENT_FREE_SHARES 是新增流通量，FREE_SHARES 为本批变动后的流通量。
func lockupTitle(r map[string]any) string {
	title := "限售解禁"
	var parts []string
	if added := num(r["CURRENT_FREE_SHARES"]); added != nil && *added >= 0 {
		text := "预计新增流通 " + lockupShares(*added)
		if after := num(r["FREE_SHARES"]); after != nil && *after > *added {
			pct := *added / (*after - *added) * 100
			if *added > 0 && pct < 0.005 {
				text += "（占原流通不足 0.01%）"
			} else if !math.IsInf(pct, 0) && pct <= math.MaxFloat64/100 {
				text += "（占原流通 " + fmtNum(pct) + "%）"
			}
		}
		parts = append(parts, text)
	}
	if total := num(r["ABLE_FREE_SHARES"]); total != nil && *total >= 0 {
		parts = append(parts, "解除限售 "+lockupShares(*total))
	}
	if len(parts) > 0 {
		title += "：" + strings.Join(parts, "，")
	}
	if typ := plain(str(r["FREE_SHARES_TYPE"])); typ != "" {
		title += "（" + typ + "）"
	}
	return title
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// day 把东财日期串 '2026-09-18 00:00:00' 转为 '2026-09-18'；认不出返回空。
func day(v any) string {
	s := str(v)
	if len(s) < 10 || !dayRe.MatchString(s[:10]) {
		return ""
	}
	return s[:10]
}

func num(v any) *float64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return &x
	case string:
		f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(x), ",", ""), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		return &f
	}
	return nil
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func plain(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func fmtNum(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func pctRange(lo, hi *float64) string {
	f := func(p *float64) string {
		if p == nil {
			return "?"
		}
		s := fmtNum(*p)
		if *p > 0 {
			s = "+" + s
		}
		return s + "%"
	}
	if lo != nil && hi != nil && *lo == *hi {
		return f(lo)
	}
	return f(lo) + "~" + f(hi)
}

func yiRange(lo, hi *float64) string {
	f := func(p *float64) string {
		if p == nil {
			return "?"
		}
		return fmtNum(*p / 1e8)
	}
	if lo != nil && hi != nil && *lo == *hi {
		return f(lo)
	}
	return f(lo) + "–" + f(hi)
}

func periodLabel(report string) string {
	if len(report) != 10 {
		return "报告期未知"
	}
	switch report[5:] {
	case "03-31":
		return report[:4] + "一季报"
	case "06-30":
		return report[:4] + "中报"
	case "09-30":
		return report[:4] + "三季报"
	case "12-31":
		return report[:4] + "年报"
	}
	return report
}
