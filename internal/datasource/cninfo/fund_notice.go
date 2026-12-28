package cninfo

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 巨潮基金栏目只填 stock 代码仍会返回全市场。不同代码共用同一组按时间倒序的首页，
// 只用 secCode 精确匹配。每次展开最多触发一组，空结果和失败也缓存，避免翻页放大请求。
type fundWindow struct {
	checked time.Time
	byCode  map[string]ds.FundNotice
}

var (
	fundRisk           = regexp.MustCompile(`溢价|停牌|复牌`)
	subscriptionChange = regexp.MustCompile(`暂停|恢复|限制|限额|调整|取消|变更|停止`)
	fundPDF            = regexp.MustCompile(`^https://static\.cninfo\.com\.cn/finalpage/([0-9]{4}-[0-9]{2}-[0-9]{2})/([0-9]+)\.(?i:pdf)$`)
)

func (c *Client) FundNotice(ctx context.Context, code string, now time.Time) ds.FundNotice {
	if !ds.IsExchangeFund(code) || !strings.HasPrefix(code, "1") {
		return ds.FundNotice{}
	}
	now = now.In(ds.Shanghai)
	c.fundMu.Lock()
	defer c.fundMu.Unlock()
	old := c.window
	if now.Before(old.checked) || now.Sub(old.checked) >= 30*time.Minute || now.YearDay() != old.checked.YearDay() {
		c.window = fundWindow{checked: now, byCode: c.loadFundWindow(ctx, now)}
	}
	return c.window.byCode[code]
}

func (c *Client) loadFundWindow(ctx context.Context, now time.Time) map[string]ds.FundNotice {
	from, to := now.AddDate(0, 0, -6).Format(time.DateOnly), now.Format(time.DateOnly)
	out := make(map[string]ds.FundNotice)
	for _, term := range []string{"溢价", "停牌", "复牌", "申购"} {
		rows, err := c.queryForm(ctx, url.Values{
			"column": {"fund"}, "tabName": {"fulltext"}, "searchkey": {term}, "seDate": {from + "~" + to},
			"pageNum": {"1"}, "pageSize": {"30"}, "sortName": {"time"}, "sortType": {"desc"}, "isHLtitle": {"false"},
		})
		if err != nil {
			return nil
		}
		for _, a := range rows {
			if a.Date < from || a.Date > to || !ds.IsExchangeFund(a.Code) || !strings.HasPrefix(a.Code, "1") {
				continue
			}
			title := PlainText(a.Title)
			if !fundRisk.MatchString(title) && !(strings.Contains(title, "申购") && subscriptionChange.MatchString(title)) {
				continue
			}
			m := fundPDF.FindStringSubmatch(a.PDFURL)
			if m == nil || m[1] != a.Date || m[2] != a.ID || strings.ContainsAny(title, "<>") {
				continue
			}
			if a.Date > out[a.Code].Date {
				out[a.Code] = ds.FundNotice{Code: a.Code, Title: title, Date: a.Date, URL: a.PDFURL}
			}
		}
	}
	return out
}
