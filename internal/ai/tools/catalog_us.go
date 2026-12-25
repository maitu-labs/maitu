package tools

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
)

// v7（12-21 主人反馈：美股、加密页的副驾拿 A 股大盘凑数）新增的 3 个只读工具：美股个股、美股大盘、加密市场。
// 数据只读本地与插件报价的内存缓存：不补清单、不补日线、不向交易所拉 K 线（见 internal/web/ai_tools_us.go）。

// usCode 与 internal/web 的 reUSCode、store.IsIntlSymbol 同口径：字母打头，最多 10 位字母数字，可带一个点号类股后缀（BRK.B）。
var usCode = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$`)

func normalizeUSCode(raw string) (string, error) {
	code := strings.NewReplacer("-", ".", "/", ".").Replace(strings.ToUpper(strings.TrimSpace(raw)))
	if !usCode.MatchString(code) {
		return "", &ArgError{Msg: "code 须为美股代码（字母），如 AAPL、BABA、BRK.B"}
	}
	return code, nil
}

func usSecurityTool(b Backend) Tool {
	return Tool{
		Name: "get_us_security",
		Description: "美股个股 / ETF / 指数（只读，需装美股插件）：名称与类型、最新报价（现价、涨跌、开高低、成交量，标明是实时、延迟还是最近一次收盘，缺昨收时涨跌不可用）、" +
			"本地日线摘要（最近收盘、近 5/20/60/250 日涨跌、最近日线收盘价距 MA20/60/200 的百分比（附基准日期和收盘价）、52 周高低、20 日均量、最近 5 根日 K）。" +
			"美股本地没有估值分位、财报、资金流、新闻公告与研报；返回的 notAvailable 列出这些项，用户问到时如实说没有数据。",
		Parameters: schema(`{"type":"object","properties":{"code":{"type":"string","description":"美股代码，如 BABA、AAPL、SPX、BRK.B"}},"required":["code"],"additionalProperties":false}`),
		Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
			var in struct {
				Code string `json:"code"`
			}
			if err := DecodeArgs(args, &in); err != nil {
				return nil, err
			}
			code, err := normalizeUSCode(in.Code)
			if err != nil {
				return nil, err
			}
			return b.USSecurity(ctx, code)
		},
	}
}

func usMarketOverviewTool(b Backend) Tool {
	return Tool{
		Name: "get_us_market_overview",
		Description: "美股大盘（只读，需装美股插件）：今天美股是否开市与常规时段（北京时间），主要指数（标普500、纳指100、道指、纳斯达克综合、费城半导体）、" +
			"热门中概股与常用 ETF 的最新价与涨跌（实时、延迟或最近一次收盘，缺昨收时涨跌不可用），以及中概股涨跌家数。美股页面的大盘背景用它，不要用 A 股的 get_market_overview。无参数。",
		Parameters: schema(`{"type":"object","properties":{},"additionalProperties":false}`),
		Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
			if err := DecodeArgs(args, &struct{}{}); err != nil {
				return nil, err
			}
			return b.USMarketOverview(ctx)
		},
	}
}

func cryptoMarketOverviewTool(b Backend) Tool {
	return Tool{
		Name: "get_crypto_market_overview",
		Description: "加密市场概况（只读，本地已同步数据）：已关注交易对的最新价、24 小时与 7 日涨跌（本地 1 小时 K 线）、涨跌家数，以及 BTC（没关注 BTC 时取第一个交易对）的多周期趋势共振。" +
			"加密页面的大盘背景用它，不要用 A 股的 get_market_overview。无参数。",
		Parameters: schema(`{"type":"object","properties":{},"additionalProperties":false}`),
		Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
			if err := DecodeArgs(args, &struct{}{}); err != nil {
				return nil, err
			}
			return b.CryptoMarketOverview(ctx)
		},
	}
}
