package eastmoney

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// ShortNamesBatch 是一次 F10 公司概况请求最多查的证券数。
const ShortNamesBatch = 50

// SecuCode 是 datacenter 的证券代码写法（600519.SH、000001.SZ、920122.BJ）；认不出交易所时返回空串。
func SecuCode(code string) string {
	if ds.IsBeijingShare(code) {
		return code + ".BJ"
	}
	switch ds.MarketPrefix(code) {
	case "sh":
		return code + ".SH"
	case "sz":
		return code + ".SZ"
	}
	return ""
}

// ShortNames 用东财 F10 公司概况（datacenter RPT_F10_BASIC_ORGINFO 的 SECURITY_NAME_ABBR）批量取证券简称。
// 它给的是不带交易所临时前缀的完整简称：除息日行情与清单里是被截断的“XD贵州茅”，这里仍是“贵州茅台”；
// 新股上市首日（N）与上市初期（C）同样给完整简称（v5 终审 P2-6 后续）。实测（2026-12-19）测试机与开发机都能访问。
// 只请求一次、不重试，走 pacer（东财进程级限速与熔断）；codes 超过 ShortNamesBatch 时只取前 ShortNamesBatch 个。
// 返回 6 位代码 → 简称；查无此代码的不出现在结果里。
func ShortNames(ctx context.Context, c *http.Client, pacer *ds.Pacer, codes []string) (map[string]string, error) {
	quoted := make([]string, 0, min(len(codes), ShortNamesBatch))
	for _, code := range codes {
		if len(quoted) == ShortNamesBatch {
			break
		}
		if sc := SecuCode(code); sc != "" {
			quoted = append(quoted, `"`+sc+`"`)
		}
	}
	if len(quoted) == 0 {
		return map[string]string{}, nil
	}
	q := url.Values{
		"reportName": {"RPT_F10_BASIC_ORGINFO"},
		"columns":    {"SECUCODE,SECURITY_NAME_ABBR"},
		"filter":     {"(SECUCODE in (" + strings.Join(quoted, ",") + "))"},
		"pageSize":   {strconv.Itoa(ShortNamesBatch)},
		"pageNumber": {"1"},
	}
	if err := pacer.Wait(ctx); err != nil {
		return nil, err
	}
	body, err := ds.GetBodyOnce(ctx, c, datacenterURL+"?"+q.Encode(), nil)
	pacer.Observe(err)
	if err != nil {
		return nil, fmt.Errorf("东财 F10 简称：%w", err)
	}
	out, err := ParseShortNames(body)
	if err != nil {
		return nil, fmt.Errorf("东财 F10 简称：%w", err)
	}
	return out, nil
}

// ParseShortNames 解析 RPT_F10_BASIC_ORGINFO 响应（code 9201 表示没有数据，返回空表）。
func ParseShortNames(body []byte) (map[string]string, error) {
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Result  *struct {
			Data []struct {
				SecuCode string `json:"SECUCODE"`
				Name     string `json:"SECURITY_NAME_ABBR"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	out := map[string]string{}
	if r.Result == nil {
		if r.Code == 9201 {
			return out, nil
		}
		return nil, fmt.Errorf("code %d: %s", r.Code, r.Message)
	}
	for _, row := range r.Result.Data {
		code, _, _ := strings.Cut(row.SecuCode, ".")
		if name := strings.TrimSpace(row.Name); len(code) == 6 && name != "" && name != code {
			out[code] = name
		}
	}
	return out, nil
}
