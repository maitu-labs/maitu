package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
)

// Backend 是工具读取数据的只读后端（由 internal/web 用现有查询能力实现）。
// 这里只允许出现读方法：任何下单、改配置、删数据、启动同步或执行外部程序的能力都不得加入。
type Backend interface {
	MarketOverview(ctx context.Context) (any, error)
	StockProfile(ctx context.Context, code string, withFlow bool) (any, error)
	StockNewsEvents(ctx context.Context, code string, days, limit int) (any, error)
	StockResearchQA(ctx context.Context, code string, parts []string) (any, error)
	QueryScreener(ctx context.Context, q ScreenerQuery) (any, error)
	PortfolioSim(ctx context.Context, q PortfolioQuery) (any, error)
	CryptoDerivatives(ctx context.Context, symbol, venue string, days int) (any, error)
	MacroSnapshot(ctx context.Context) (any, error)
	CustomBacktestPreview(ctx context.Context, spec backtest.CustomSpec) (any, error)
	MultiFactorPreview(ctx context.Context, spec backtest.MultiFactorSpec) (any, error)
	SearchNotes(ctx context.Context, keyword, target string, limit int) (any, error)
	// v4 P2 新增（见 catalog_v4.go）。
	TrackRecord(ctx context.Context, kind string, horizon int) (any, error)
	MarketCloudSummary(ctx context.Context, top int) (any, error)
	UnusualMoves(ctx context.Context, mineOnly bool, limit int) (any, error)
	MarketNews(ctx context.Context, minImportance, hours, limit int, mineOnly bool) (any, error)
	DataHealth(ctx context.Context) (any, error)
	// v7 新增（见 catalog_us.go）：美股个股、美股大盘、加密市场。
	USSecurity(ctx context.Context, code string) (any, error)
	USMarketOverview(ctx context.Context) (any, error)
	CryptoMarketOverview(ctx context.Context) (any, error)
}

// ScreenerQuery 是 query_screener 的已校验条件。
type ScreenerQuery struct {
	Kind             string   `json:"kind,omitempty"`
	Keyword          string   `json:"keyword,omitempty"`
	Industry         string   `json:"industry,omitempty"`
	Concept          string   `json:"concept,omitempty"`
	PEMin            *float64 `json:"peMin,omitempty"`
	PEMax            *float64 `json:"peMax,omitempty"`
	PBMin            *float64 `json:"pbMin,omitempty"`
	PBMax            *float64 `json:"pbMax,omitempty"`
	PEPctMax         *float64 `json:"pePctMax,omitempty"`
	PBPctMax         *float64 `json:"pbPctMax,omitempty"`
	IndustryPEPctMax *float64 `json:"industryPePctMax,omitempty"`
	ROEMin           *float64 `json:"roeMin,omitempty"`
	DivYieldMin      *float64 `json:"divYieldMin,omitempty"`
	ProfitYoYMin     *float64 `json:"profitYoYMin,omitempty"`
	DebtRatioMax     *float64 `json:"debtRatioMax,omitempty"`
	MVMin            *float64 `json:"mvMin,omitempty"`
	MVMax            *float64 `json:"mvMax,omitempty"`
	PriceMin         *float64 `json:"priceMin,omitempty"`
	PriceMax         *float64 `json:"priceMax,omitempty"`
	ChgMin           *float64 `json:"chgMin,omitempty"`
	ChgMax           *float64 `json:"chgMax,omitempty"`
	AmtMin           *float64 `json:"amtMin,omitempty"`
	AmtMax           *float64 `json:"amtMax,omitempty"`
	TurnoverMin      *float64 `json:"turnoverMin,omitempty"`
	TurnoverMax      *float64 `json:"turnoverMax,omitempty"`
	Vol20Max         *float64 `json:"vol20Max,omitempty"`
	Prefix           string   `json:"prefix,omitempty"`
	Market           string   `json:"market,omitempty"`
	Exclude          string   `json:"exclude,omitempty"`
	Ret20Min         *float64 `json:"ret20Min,omitempty"`
	Ret20Max         *float64 `json:"ret20Max,omitempty"`
	AboveMA200       *bool    `json:"aboveMa200,omitempty"`
	WatchedOnly      bool     `json:"watchedOnly,omitempty"`
	Sort             string   `json:"sort,omitempty"`
	Asc              bool     `json:"asc,omitempty"`
	Limit            int      `json:"limit,omitempty"`
	Offset           int      `json:"offset,omitempty"`
}

// Filter 换成选股页同一套筛选条件。
func (q ScreenerQuery) Filter() screen.Filter {
	f := screen.Filter{
		Kind: q.Kind, Q: q.Keyword, Industry: q.Industry, Board: q.Concept, Prefix: q.Prefix, Market: q.Market, Exclude: q.Exclude, Watched: q.WatchedOnly,
		PriceMin: q.PriceMin, PriceMax: q.PriceMax, ChgMin: q.ChgMin, ChgMax: q.ChgMax, AmtMin: q.AmtMin, AmtMax: q.AmtMax,
		TurnoverMin: q.TurnoverMin, TurnoverMax: q.TurnoverMax, MVMin: q.MVMin, MVMax: q.MVMax,
		PEMin: q.PEMin, PEMax: q.PEMax, PBMin: q.PBMin, PBMax: q.PBMax, PEPctMax: q.PEPctMax, PBPctMax: q.PBPctMax, IndustryPEPctMax: q.IndustryPEPctMax,
		ROEMin: q.ROEMin, DivYieldMin: q.DivYieldMin, ProfitYoYMin: q.ProfitYoYMin, DebtRatioMax: q.DebtRatioMax,
		Ret20Min: q.Ret20Min, Ret20Max: q.Ret20Max, Vol20Max: q.Vol20Max,
	}
	if q.AboveMA200 != nil {
		f.AboveMA200 = map[bool]string{true: "1", false: "0"}[*q.AboveMA200]
	}
	return f
}

// PortfolioQuery 指定要展开的组合或模拟账户（0 表示只列清单）。
type PortfolioQuery struct {
	PortfolioID int64 `json:"portfolioId,omitempty"`
	AccountID   int64 `json:"accountId,omitempty"`
}

// 只读工具名白名单（测试断言注册表与此一致，新增工具须同步评审）。
var ReadOnlyToolNames = []string{
	"get_market_overview", "get_stock_profile", "get_stock_news_and_events", "get_stock_research_and_qa",
	"query_screener", "get_portfolio_and_sim", "get_crypto_derivatives", "get_macro_snapshot",
	"run_custom_backtest_preview", "run_multifactor_preview", "search_research_notes",
	// v4 P2
	"get_track_record", "get_market_cloud_summary", "get_unusual_moves", "get_market_news", "get_data_health",
	// v7：美股与加密
	"get_us_security", "get_us_market_overview", "get_crypto_market_overview",
}

const (
	maxScreenerRows   = 100 // 实际给多少行还受单工具字节上限约束（见 internal/web/ai_tools_screener.go）
	maxMultiFactorPer = 36
	// 带选股筛选条件时每期还要重建一次全市场选股截面，只读试算的期数上限更低
	maxMultiFactorScreenPer = 18
)

var (
	stockCode   = regexp.MustCompile(`^[0-9]{6}$`)
	cryptoPair  = regexp.MustCompile(`^[A-Z0-9]{2,15}USDT$`)
	screenSorts = []string{"mv", "pe", "pb", "pePct", "pbPct", "roe", "divYieldTtm", "profitYoY", "debtRatio", "vol20", "ret20", "ret60", "distMa200", "amount", "industryPePct", "industryPbPct", "price", "close", "chg", "turnover"}
	qaParts     = []string{"reports", "qa", "lhb"}
)

func schema(s string) json.RawMessage { return json.RawMessage(s) }

func normalizeCode(raw string) (string, error) {
	code := strings.TrimSpace(raw)
	for _, prefix := range []string{"sh", "sz", "bj", "SH", "SZ", "BJ"} {
		code = strings.TrimPrefix(code, prefix)
	}
	code = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(code), ".SH"), ".SZ"), ".BJ")
	if !stockCode.MatchString(code) {
		return "", &ArgError{Msg: "code 须为 6 位 A 股/ETF 代码，如 600519"}
	}
	return code, nil
}

func clampInt(v, def, lo, hi int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

// NewReadOnlyRegistry 构建 19 个只读投研工具（v3 的 11 个 + v4 P2 的 5 个 + v7 的美股、加密 3 个）。
func NewReadOnlyRegistry(b Backend) *Registry {
	return NewRegistry(
		Tool{
			Name:        "get_market_overview",
			Description: "A 股大盘总览（仅 A 股；美股页用 get_us_market_overview，加密页用 get_crypto_market_overview）：温度计最新打分/分档与持仓建议、宽基指数估值雷达（PE 分位/ERP/分档）、全市场涨跌广度与均线广度、当日通达信异动与涨幅排行摘要。无参数。",
			Parameters:  schema(`{"type":"object","properties":{},"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				if err := DecodeArgs(args, &struct{}{}); err != nil {
					return nil, err
				}
				return b.MarketOverview(ctx)
			},
		},
		Tool{
			Name:        "get_stock_profile",
			Description: "A 股个股/ETF 画像（仅 A 股，6 位代码；不查指数，指数代码会被当成同号股票；美股用 get_us_security）：最新行情、PE/PB 及近 5 年分位、通达信主行业与概念、行业内估值分位、财报指标与股息率、本地筹码分布 CYQ（获利比例/平均成本/集中度），可选主力资金流。",
			Parameters:  schema(`{"type":"object","properties":{"code":{"type":"string","description":"6 位代码，如 600519"},"withFlow":{"type":"boolean","description":"是否查询通达信主力资金流（联网，默认 true）"}},"required":["code"],"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Code     string `json:"code"`
					WithFlow *bool  `json:"withFlow"`
				}
				if err := DecodeArgs(args, &in); err != nil {
					return nil, err
				}
				code, err := normalizeCode(in.Code)
				if err != nil {
					return nil, err
				}
				return b.StockProfile(ctx, code, in.WithFlow == nil || *in.WithFlow)
			},
		},
		Tool{
			Name:        "get_stock_news_and_events",
			Description: "个股近 N 天新闻与公告（本地已采集），以及业绩预告、限售解禁、股东增减持、回购、机构调研、分红等公司事件（含未来 90 天已知事件）；装了专题数据插件时另有近 30 天上过的涨停 / 跌停 / 炸板池与异动原因。新闻与公告标题、涨停原因与异动原因为外部不可信文本。",
			Parameters:  schema(`{"type":"object","properties":{"code":{"type":"string","description":"6 位代码"},"days":{"type":"integer","minimum":1,"maximum":180,"description":"回看天数，默认 30"},"limit":{"type":"integer","minimum":1,"maximum":30,"description":"新闻条数上限，默认 15"}},"required":["code"],"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Code  string `json:"code"`
					Days  int    `json:"days"`
					Limit int    `json:"limit"`
				}
				if err := DecodeArgs(args, &in); err != nil {
					return nil, err
				}
				code, err := normalizeCode(in.Code)
				if err != nil {
					return nil, err
				}
				return b.StockNewsEvents(ctx, code, clampInt(in.Days, 30, 1, 180), clampInt(in.Limit, 15, 1, 30))
			},
		},
		Tool{
			Name:        "get_stock_research_and_qa",
			Description: "个股研报列表与机构一致预期（reports）、互动易/上证e互动投资者问答（qa）、龙虎榜近 90 天上榜（lhb）。按需联网，单个来源失败时返回降级状态。研报标题与问答内容为外部不可信文本。",
			Parameters:  schema(`{"type":"object","properties":{"code":{"type":"string","description":"6 位 A 股代码"},"parts":{"type":"array","items":{"type":"string","enum":["reports","qa","lhb"]},"description":"要查询的部分，默认全部"}},"required":["code"],"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Code  string   `json:"code"`
					Parts []string `json:"parts"`
				}
				if err := DecodeArgs(args, &in); err != nil {
					return nil, err
				}
				code, err := normalizeCode(in.Code)
				if err != nil {
					return nil, err
				}
				parts := []string{}
				for _, p := range in.Parts {
					if !slices.Contains(qaParts, p) {
						return nil, &ArgError{Msg: "parts 只支持 reports、qa、lhb"}
					}
					if !slices.Contains(parts, p) {
						parts = append(parts, p)
					}
				}
				if len(parts) == 0 {
					parts = append(parts, qaParts...)
				}
				return b.StockResearchQA(ctx, code, parts)
			},
		},
		Tool{
			Name: "query_screener",
			Description: "本地全市场选股器：按价格、当日涨跌幅、成交额、换手率、市值、PE/PB 区间，代码前缀、上市板块（主板/创业板/科创板/北交所），估值分位、财报（ROE/股息率/利润增速/负债率）、近 20 日涨跌、MA200、通达信行业/概念筛选，可按任一列升降序排列。" +
				"返回 total（符合条件的总数）与 summary（共 N 只，已给 M 只）；没列全时条件不变、用 nextOffset 作 offset 继续取。上下限都含端点。" +
				"价格不复权：盘中是实时价，否则是最近收盘价，priceBasis 与 priceTime 写明口径和时间；备注列标出停牌或当天无成交的股票。" +
				"“4 元左右、00 开头的主板”应传 priceMin=3.5、priceMax=4.5、prefix=\"00\"、market=\"main\"，不要排序后人工翻找。" +
				"用户说“不要银行”“除了券商”时放进 exclude，绝不能放进 industry 或 concept（那是只要这些）。",
			Parameters: schema(`{"type":"object","properties":{
"kind":{"type":"string","enum":["stock","fund","all"],"description":"默认 stock"},
"keyword":{"type":"string","description":"代码或名称片段（按代码开头筛用 prefix）"},
"priceMin":{"type":"number","minimum":0,"description":"价格下限（元，不复权）"},"priceMax":{"type":"number","minimum":0},
"prefix":{"type":"string","description":"代码前缀，如 00；多个用逗号分隔"},
"market":{"type":"string","description":"上市板块：main 主板 / chinext 创业板 / star 科创板 / bse 北交所，多个用逗号分隔"},
"chgMin":{"type":"number","description":"当日涨跌幅下限（%）"},"chgMax":{"type":"number"},
"amtMin":{"type":"number","description":"最近交易日成交额下限（万元）"},"amtMax":{"type":"number"},
"turnoverMin":{"type":"number","description":"最近交易日换手率下限（%）"},"turnoverMax":{"type":"number"},
"vol20Max":{"type":"number","description":"20 日年化波动上限（%）"},
"industry":{"type":"string","description":"通达信行业名或代码"},
"concept":{"type":"string","description":"通达信概念/板块名或代码"},
"exclude":{"type":"string","description":"要排除的行业或概念名称，多个用逗号分隔，如 银行,地产；不要 ST 用 ST板块。先按 industry/concept 取，再去掉这些"},
"peMin":{"type":"number"},"peMax":{"type":"number"},"pbMin":{"type":"number"},"pbMax":{"type":"number"},
"pePctMax":{"type":"number","description":"近 5 年 PE 分位上限 0–100"},"pbPctMax":{"type":"number"},
"industryPePctMax":{"type":"number","description":"行业内 PE 分位上限 0–100"},
"roeMin":{"type":"number","description":"ROE 下限（%）"},"divYieldMin":{"type":"number","description":"股息率下限（%）"},
"profitYoYMin":{"type":"number","description":"净利润同比下限（%）"},"debtRatioMax":{"type":"number","description":"资产负债率上限（%）"},
"mvMin":{"type":"number","description":"总市值下限（亿元）"},"mvMax":{"type":"number"},
"ret20Min":{"type":"number","description":"近 20 日涨跌幅下限（%）"},"ret20Max":{"type":"number"},
"aboveMa200":{"type":"boolean"},"watchedOnly":{"type":"boolean","description":"仅自选"},
"sort":{"type":"string","enum":["mv","pe","pb","pePct","pbPct","roe","divYieldTtm","profitYoY","debtRatio","vol20","ret20","ret60","distMa200","amount","industryPePct","industryPbPct","price","close","chg","turnover"],"description":"默认 mv 总市值；price 价格，chg 当日涨跌幅，amount 成交额，turnover 换手率"},
"asc":{"type":"boolean","description":"升序，默认降序"},
"limit":{"type":"integer","minimum":1,"maximum":100,"description":"每页条数，默认 50；一次装不下时会少给并写明"},
"offset":{"type":"integer","minimum":0,"description":"从第几只之后开始（翻页用上次的 nextOffset）"}},"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var q ScreenerQuery
				if err := DecodeArgs(args, &q); err != nil {
					return nil, err
				}
				if q.Kind == "" {
					q.Kind = "stock"
				}
				if !slices.Contains([]string{"stock", "fund", "all"}, q.Kind) {
					return nil, &ArgError{Msg: "kind 只支持 stock/fund/all"}
				}
				if q.Sort != "" && !slices.Contains(screenSorts, q.Sort) {
					return nil, &ArgError{Msg: "不支持的排序字段 " + q.Sort}
				}
				for _, s := range []*string{&q.Keyword, &q.Industry, &q.Concept} {
					*s = strings.TrimSpace(*s)
					if len([]rune(*s)) > 30 {
						return nil, &ArgError{Msg: "关键词过长"}
					}
				}
				f := q.Filter()
				if err := f.Validate(); err != nil {
					return nil, &ArgError{Msg: err.Error()}
				}
				if q.Offset < 0 {
					return nil, &ArgError{Msg: "offset 不能为负"}
				}
				q.Limit = clampInt(q.Limit, 50, 1, maxScreenerRows)
				return b.QueryScreener(ctx, q)
			},
		},
		Tool{
			Name:        "get_portfolio_and_sim",
			Description: "组合与模拟盘（只读）：不带参数时列出全部组合与模拟账户；portfolioId 展开组合持仓与 Brinson 行业归因；accountId 展开模拟账户资金/持仓/绩效/近期成交复盘与风控熔断状态（内存回放，不撮合、不写库）。",
			Parameters:  schema(`{"type":"object","properties":{"portfolioId":{"type":"integer","minimum":1},"accountId":{"type":"integer","minimum":1}},"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var q PortfolioQuery
				if err := DecodeArgs(args, &q); err != nil {
					return nil, err
				}
				if q.PortfolioID < 0 || q.AccountID < 0 {
					return nil, &ArgError{Msg: "id 须为正整数"}
				}
				return b.PortfolioSim(ctx, q)
			},
		},
		Tool{
			Name:        "get_crypto_derivatives",
			Description: "加密现货/永续衍生品：最新价、资金费率（年化）、持仓量 OI、基差、多空比，以及过热/冰点共振信号与多周期趋势共振（本地已同步数据）。",
			Parameters:  schema(`{"type":"object","properties":{"symbol":{"type":"string","description":"交易对，如 BTCUSDT"},"venue":{"type":"string","enum":["okx","binance"],"description":"默认 okx"},"days":{"type":"integer","minimum":1,"maximum":30,"description":"回看天数，默认 7"}},"required":["symbol"],"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Symbol string `json:"symbol"`
					Venue  string `json:"venue"`
					Days   int    `json:"days"`
				}
				if err := DecodeArgs(args, &in); err != nil {
					return nil, err
				}
				symbol := strings.ToUpper(strings.NewReplacer("-", "", "/", "", "_", "").Replace(strings.TrimSpace(in.Symbol)))
				if !cryptoPair.MatchString(symbol) {
					return nil, &ArgError{Msg: "symbol 须形如 BTCUSDT"}
				}
				venue := strings.ToLower(strings.TrimSpace(in.Venue))
				if venue == "" {
					venue = "okx"
				}
				if venue != "okx" && venue != "binance" {
					return nil, &ArgError{Msg: "venue 只支持 okx/binance"}
				}
				return b.CryptoDerivatives(ctx, symbol, venue, clampInt(in.Days, 7, 1, 30))
			},
		},
		Tool{
			Name:        "get_macro_snapshot",
			Description: "宏观快照：中国社融、PMI、LPR、中债国债收益率曲线（按需联网，日级缓存），以及全球主要股指（美/港/日/欧等）本地最新收盘与涨跌。无参数。",
			Parameters:  schema(`{"type":"object","properties":{},"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				if err := DecodeArgs(args, &struct{}{}); err != nil {
					return nil, err
				}
				return b.MacroSnapshot(ctx)
			},
		},
		customBacktestTool(b),
		multiFactorTool(b),
		Tool{
			Name:        "search_research_notes",
			Description: "检索用户自己的研究笔记：按关键词（标题/正文/标签）和/或标的（如 stock:600519、fund:510300、portfolio:1、general）。",
			Parameters:  schema(`{"type":"object","properties":{"keyword":{"type":"string"},"target":{"type":"string","description":"如 stock:600519"},"limit":{"type":"integer","minimum":1,"maximum":20,"description":"默认 10"}},"additionalProperties":false}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Keyword string `json:"keyword"`
					Target  string `json:"target"`
					Limit   int    `json:"limit"`
				}
				if err := DecodeArgs(args, &in); err != nil {
					return nil, err
				}
				in.Keyword, in.Target = strings.TrimSpace(in.Keyword), strings.TrimSpace(in.Target)
				if len([]rune(in.Keyword)) > 40 || len(in.Target) > 80 {
					return nil, &ArgError{Msg: "关键词或标的过长"}
				}
				if code, err := normalizeCode(in.Target); err == nil {
					in.Target = "stock:" + code
				}
				return b.SearchNotes(ctx, in.Keyword, in.Target, clampInt(in.Limit, 10, 1, 20))
			},
		},
		trackRecordTool(b), marketCloudTool(b), unusualMovesTool(b), marketNewsTool(b), dataHealthTool(b),
		usSecurityTool(b), usMarketOverviewTool(b), cryptoMarketOverviewTool(b),
	)
}

// AIRules 只用于模型输出与工具入参。保留原 CustomRule 的存储格式和历史解码行为。
type AIRules []backtest.CustomRule

func (rules *AIRules) UnmarshalJSON(data []byte) error {
	// 外层指针遮蔽内嵌的 float64，区分缺失或 null 与真正的 0。
	var input []struct {
		backtest.CustomRule
		Value *float64 `json:"value"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return err
	}
	out := make(AIRules, len(input))
	for i, r := range input {
		if r.Value != nil {
			r.CustomRule.Value = *r.Value
		} else if r.NeedsThreshold() {
			return &ArgError{Msg: fmt.Sprintf("第 %d 条 %s 规则须提供数字 value，允许 0", i+1, r.Type)}
		}
		out[i] = r.CustomRule
	}
	*rules = out
	return nil
}

func customBacktestTool(b Backend) Tool {
	types, _ := json.Marshal(backtest.DraftRuleTypes)
	ops, _ := json.Marshal(backtest.DraftRuleOps)
	guide, _ := json.Marshal(backtest.DraftRuleGuide())
	rule := `{"type":"object","description":` + string(guide) + `,"properties":{"type":{"type":"string","enum":` + string(types) + `},"op":{"type":"string","enum":` + string(ops) + `},"param1":{"type":"integer"},"param2":{"type":"integer"},"value":{"type":"number"}},"required":["type","op"],"additionalProperties":false}`
	risk := `{"type":"number","minimum":0,"maximum":300,"description":"百分数，8 表示 8%，0 关闭（默认）"}`
	return Tool{
		Name:        "run_custom_backtest_preview",
		Description: "只读试算单标的自定义规则策略（A 股/ETF/宽基指数/加密，仅用本地数据，不落库、不联网刷新），返回收益、回撤、夏普、样本内外与年度表现及最近交易，assumptions 是实际试算参数。",
		Timeout:     90 * time.Second,
		Parameters: schema(`{"type":"object","properties":{
"target":{"type":"object","properties":{"kind":{"type":"string","enum":["stock","fund","index","crypto"]},"code":{"type":"string","description":"6 位代码 / 指数代码 / 加密如 BTC-USDT"},"venue":{"type":"string","enum":["okx","binance"]},"market":{"type":"string","enum":["spot","perp"]}},"required":["kind","code"],"additionalProperties":false},
"from":{"type":"string","description":"YYYY-MM-DD"},"to":{"type":"string"},"split":{"type":"string","description":"样本内外分界日，可选"},
"buyLogic":{"type":"string","enum":["and","or"]},"buyRules":{"type":"array","maxItems":6,"items":` + rule + `},
"sellLogic":{"type":"string","enum":["and","or"]},"sellRules":{"type":"array","maxItems":6,"items":` + rule + `},
"positionPct":{"type":"number","exclusiveMinimum":0,"maximum":1,"default":1,"description":"最大仓位，大于 0 且不超过 1，三成填 0.3，默认 1（满仓）"},
"stopLossPct":` + risk + `,"takeProfitPct":` + risk + `,"trailingPct":` + risk + `,
"costBps":{"type":"number","minimum":0,"maximum":200,"description":"单边交易成本（基点），默认 10"},"execLag":{"type":"integer","enum":[0,1],"description":"成交时点：1 下一交易日收盘成交（默认）；0 信号当日收盘成交，存在前视偏差、结果偏乐观"}},"required":["target","from","buyRules"],"additionalProperties":false}`),
		Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
			var in struct {
				Target        backtest.CustomTarget `json:"target"`
				From          string                `json:"from"`
				To            string                `json:"to"`
				Split         string                `json:"split"`
				BuyLogic      string                `json:"buyLogic"`
				BuyRules      AIRules               `json:"buyRules"`
				SellLogic     string                `json:"sellLogic"`
				SellRules     AIRules               `json:"sellRules"`
				PositionPct   json.RawMessage       `json:"positionPct"`
				StopLossPct   float64               `json:"stopLossPct"`
				TakeProfitPct float64               `json:"takeProfitPct"`
				TrailingPct   float64               `json:"trailingPct"`
				CostBps       *float64              `json:"costBps"`
				ExecLag       *int                  `json:"execLag"`
			}
			if err := DecodeArgs(args, &in); err != nil {
				return nil, err
			}
			if len(in.BuyRules) > 6 || len(in.SellRules) > 6 {
				return nil, &ArgError{Msg: "买卖规则各最多 6 条"}
			}
			spec := backtest.CustomSpec{
				Target: in.Target, From: in.From, To: in.To, Split: in.Split,
				BuyLogic: defaultLogic(in.BuyLogic), BuyRules: in.BuyRules, SellLogic: defaultLogic(in.SellLogic), SellRules: in.SellRules,
				PositionPct: 1, StopLossPct: in.StopLossPct, TakeProfitPct: in.TakeProfitPct, TrailingPct: in.TrailingPct,
				CostBps: 10, ExecLag: 1,
			}
			if in.PositionPct != nil {
				var pct float64
				if json.Unmarshal(in.PositionPct, &pct) != nil || pct <= 0 || pct > 1 {
					return nil, &ArgError{Msg: "positionPct 须大于 0 且不超过 1，三成填 0.3"}
				}
				spec.PositionPct = pct
			}
			if err := backtest.ValidateStrategyDraft(backtest.StrategyDraft{
				BuyLogic: spec.BuyLogic, BuyRules: spec.BuyRules, SellLogic: spec.SellLogic, SellRules: spec.SellRules,
				StopLossPct: spec.StopLossPct, TakeProfitPct: spec.TakeProfitPct, TrailingPct: spec.TrailingPct,
			}); err != nil {
				return nil, &ArgError{Msg: err.Error()}
			}
			if spec.SellRules == nil {
				spec.SellRules = []backtest.CustomRule{}
			}
			if in.CostBps != nil {
				if *in.CostBps < 0 || *in.CostBps > 200 {
					return nil, &ArgError{Msg: "costBps 须在 0–200 之间"}
				}
				spec.CostBps = *in.CostBps
			}
			if in.ExecLag != nil {
				spec.ExecLag = *in.ExecLag
			}
			if spec.Target.Kind == "stock" || spec.Target.Kind == "fund" {
				code, err := normalizeCode(spec.Target.Code)
				if err != nil {
					return nil, err
				}
				spec.Target.Code = code
			}
			if err := backtest.ValidateCustomSpec(&spec); err != nil {
				return nil, &ArgError{Msg: err.Error()}
			}
			return b.CustomBacktestPreview(ctx, spec)
		},
	}
}

func defaultLogic(v string) string {
	if v == "" {
		return "and"
	}
	return v
}

// 多因子试算的时限：小内存部署要排队，排队和计算分开计（Backend 用这两个值）。
const (
	MultiFactorQueueLimit = 2 * time.Minute
	MultiFactorRunLimit   = 2 * time.Minute
)

func multiFactorTool(b Backend) Tool {
	return Tool{
		Name: "run_multifactor_preview",
		Description: fmt.Sprintf("只读试算多因子截面选股回测（本地数据，不落库）：因子权重 value/pb/quality/dividend/growth/lowVol/momentum（0–100），按月/双周/周调仓，最多 %d 个调仓期（如月频约 3 年）。"+
			"可选 screen 为与选股页同口径的选股条件（键名同选股页查询参数，如 q/board/watched，aboveMa200 为 \"1\"/\"0\"），每个调仓决策日只用当日及以前的数据过滤股票池（行业/板块/自选按当前成分），带 screen 时最多 %d 期。", maxMultiFactorPer, maxMultiFactorScreenPer),
		Timeout: MultiFactorQueueLimit + MultiFactorRunLimit + 5*time.Second,
		Parameters: schema(`{"type":"object","properties":{
"from":{"type":"string","description":"YYYY-MM-DD"},"to":{"type":"string","description":"默认今天"},
"weights":{"type":"object","properties":{"value":{"type":"number"},"pb":{"type":"number"},"quality":{"type":"number"},"dividend":{"type":"number"},"growth":{"type":"number"},"lowVol":{"type":"number"},"momentum":{"type":"number"}},"additionalProperties":false},
"rebalance":{"type":"string","enum":["monthly","biweekly","weekly"]},"topN":{"type":"integer","minimum":3,"maximum":50},
"weighting":{"type":"string","enum":["equal","inv_vol"]},"excludeST":{"type":"boolean"},"minAvgAmount":{"type":"number","description":"近 20 日日均成交额下限（万元）"},
"maxPerIndustry":{"type":"integer","minimum":0,"maximum":50},"costBps":{"type":"number"},
"screen":{"type":"object","description":"选股条件（与选股页同口径，均为可选；百分比字段单位为 %，市值单位亿元）","properties":{
"q":{"type":"string","description":"代码/名称关键字"},"industry":{"type":"string","description":"通达信行业代码或名称"},"board":{"type":"string","description":"通达信行业/概念板块代码或名称"},"exclude":{"type":"string","description":"要排除的行业或概念，多个用逗号分隔"},
"peMin":{"type":"number"},"peMax":{"type":"number"},"pbMin":{"type":"number"},"pbMax":{"type":"number"},
"pePctMax":{"type":"number","description":"近 5 年 PE 分位上限 0–100"},"pbPctMax":{"type":"number","description":"近 5 年 PB 分位上限 0–100"},"industryPePctMax":{"type":"number","description":"行业内 PE 分位上限 0–100"},
"priceMin":{"type":"number","description":"当日不复权收盘价下限（元）"},"priceMax":{"type":"number"},"chgMin":{"type":"number","description":"当日涨跌幅下限（%）"},"chgMax":{"type":"number"},
"turnoverMin":{"type":"number","description":"换手率下限（%）"},"turnoverMax":{"type":"number"},"prefix":{"type":"string","description":"代码前缀，如 00"},"market":{"type":"string","description":"main 主板 / chinext 创业板 / star 科创板 / bse 北交所，多个用逗号分隔"},
"mvMin":{"type":"number","description":"总市值下限（亿元）"},"mvMax":{"type":"number"},"ret20Min":{"type":"number","description":"前 20 日涨跌下限（%）"},"ret20Max":{"type":"number"},
"roeMin":{"type":"number"},"divYieldMin":{"type":"number"},"profitYoYMin":{"type":"number"},"debtRatioMax":{"type":"number"},"vol20Max":{"type":"number","description":"20 日年化波动上限（%）"},
"aboveMa200":{"type":"string","enum":["1","0"],"description":"1 站上 MA200，0 位于下方"},"watched":{"type":"boolean","description":"仅自选（按当前自选清单）"}},"additionalProperties":false}},"required":["from","weights"],"additionalProperties":false}`),
		Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
			var spec backtest.MultiFactorSpec
			if err := DecodeArgs(args, &spec); err != nil {
				return nil, err
			}
			if spec.StampDutyBps == 0 {
				spec.StampDutyBps = 5
			}
			if err := spec.Validate(); err != nil {
				return nil, &ArgError{Msg: err.Error()}
			}
			limit := maxMultiFactorPer
			if spec.Screen != nil {
				limit = maxMultiFactorScreenPer
			}
			if n := rebalancePeriods(spec); n > limit {
				return nil, &ArgError{Msg: fmt.Sprintf("调仓期数约 %d 期，超过只读试算上限 %d 期，请缩短区间或降低调仓频率", n, limit)}
			}
			return b.MultiFactorPreview(ctx, spec)
		},
	}
}

// rebalancePeriods 估算调仓期数（按自然日折算，略偏保守）。
func rebalancePeriods(spec backtest.MultiFactorSpec) int {
	from, err := time.Parse(time.DateOnly, spec.From)
	if err != nil {
		return 0
	}
	to := time.Now()
	if spec.To != "" {
		if t, err := time.Parse(time.DateOnly, spec.To); err == nil {
			to = t
		}
	}
	days := int(to.Sub(from).Hours() / 24)
	switch spec.Rebalance {
	case "weekly":
		return days / 7
	case "biweekly":
		return days / 14
	default:
		return days / 30
	}
}
