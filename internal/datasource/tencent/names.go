package tencent

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"

	ds "market-thermometer/internal/datasource"
)

// QuoteNamesBatch 是 QuoteNames 单次请求的代码上限。
const QuoteNamesBatch = 60

// quotePrefix 返回腾讯报价的市场前缀：沪 sh、深 sz、北交所 bj；其他返回 ""。
func quotePrefix(code string) string {
	if ds.IsBeijingShare(code) {
		return "bj"
	}
	return ds.MarketPrefix(code)
}

// QuoteNames 用腾讯简版报价（qt.gtimg.cn/q=s_sh600519,s_bj920000…）批量取证券名称，作为通达信清单与东财之后的
// 单只兜底。实测（2026-12-10）：响应为 GBK 编码，北交所用 bj 前缀；每行 v_s_sh600519="1~贵州茅台~600519~…"。
// 只请求一次、不重试；codes 超过 QuoteNamesBatch 时只取前 QuoteNamesBatch 个。
func QuoteNames(ctx context.Context, c *http.Client, codes []string) (map[string]string, error) {
	parts := make([]string, 0, min(len(codes), QuoteNamesBatch))
	for _, code := range codes {
		if len(parts) == QuoteNamesBatch {
			break
		}
		if p := quotePrefix(code); p != "" {
			parts = append(parts, "s_"+p+code)
		}
	}
	text, err := namesText(ctx, c, parts)
	if err != nil {
		return nil, err
	}
	return parseQuoteNames(text), nil
}

// KeyedNames 按带市场前缀的代码（sh000922）查名称，返回同样的键。指数用它：000922 不带前缀时是深市的佳电股份。
func KeyedNames(ctx context.Context, c *http.Client, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for start := 0; start < len(keys); start += QuoteNamesBatch {
		batch := keys[start:min(start+QuoteNamesBatch, len(keys))]
		parts := make([]string, len(batch))
		for i, k := range batch {
			parts[i] = "s_" + k
		}
		text, err := namesText(ctx, c, parts)
		if err != nil {
			return out, err
		}
		for _, k := range batch {
			if _, rest, ok := strings.Cut(text, "v_s_"+k+"=\""); ok {
				line, _, _ := strings.Cut(rest, "\"")
				if f := strings.Split(line, "~"); len(f) > 2 {
					out[k] = strings.TrimSpace(f[1])
				}
			}
		}
	}
	return out, nil
}

func namesText(ctx context.Context, c *http.Client, parts []string) (string, error) {
	if len(parts) == 0 {
		return "", nil
	}
	body, err := ds.GetBodyOnce(ctx, c, "https://qt.gtimg.cn/q="+strings.Join(parts, ","), nil)
	if err != nil {
		return "", fmt.Errorf("腾讯报价取名称：%w", err)
	}
	text, err := simplifiedchinese.GBK.NewDecoder().String(string(body))
	if err != nil {
		return "", fmt.Errorf("腾讯报价取名称：GBK 解码：%w", err)
	}
	return text, nil
}

// parseQuoteNames 解析简版报价，返回 代码 → 名称；查无此代码的行（v_pv_none_match 等）忽略。
func parseQuoteNames(text string) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(text, ";") {
		start := strings.IndexByte(line, '"')
		end := strings.LastIndexByte(line, '"')
		if start < 0 || end <= start+1 {
			continue
		}
		f := strings.Split(line[start+1:end], "~")
		if len(f) < 3 {
			continue
		}
		code, name := strings.TrimSpace(f[2]), strings.TrimSpace(f[1])
		if len(code) == 6 && name != "" && name != code {
			out[code] = name
		}
	}
	return out
}
