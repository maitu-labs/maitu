package registry

import (
	"strings"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

// KeyPrefixBuiltin 是内置策略 key 的前缀。
const KeyPrefixBuiltin = "builtin:"

// 温度计内置策略在 backtest.Run 结果里对应的持仓线。
const (
	LineValuation = "valuation"
	LineLayered   = "layered"
	LineSignal    = "thermometer"
)

// Builtin 是一条内置策略：只读，定义只在代码里，升级版本时内容跟着代码走。
type Builtin struct {
	Slug        string
	Name        string
	Kind        string
	Description string // 原模板的介绍（rule / rotation）
	Summary     string // 非空时覆盖按 spec 生成的白话
	Formula     string
	Homeable    bool // 能否设为首页在用
	Copyable    bool
	Line        string                 // thermo：backtest.Run 里对应的持仓线
	Params      *engine.Params         // thermo
	Custom      *backtest.CustomSpec   // rule
	Rotation    *backtest.RotationSpec // rotation
}

// Key 返回内置策略的 key。
func (b Builtin) Key() string { return KeyPrefixBuiltin + b.Slug }

// TemplateID 是旧接口 GET /api/custom-strategies 的 templates[].id（不带前缀）。
func (b Builtin) TemplateID() string { return b.Slug }

func customDefaults(s backtest.CustomSpec) *backtest.CustomSpec {
	if s.Target.Code == "" {
		s.Target = backtest.CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}
	}
	if s.From == "" {
		s.From = "2014-01-01"
	}
	if s.Split == "" {
		s.Split = "2021-01-01"
	}
	if s.CostBps == 0 {
		s.CostBps = 5
	}
	if s.PositionPct == 0 {
		s.PositionPct = 1
	}
	return &s
}

// rotationDefaults 与 web/src/RotationStrategy.tsx 的 defaults 相同（3 个轮动模板由此展开）。
func rotationDefaults() backtest.RotationSpec {
	return backtest.RotationSpec{
		Universe: []string{"510300", "159915", "588000"}, Lookback: 20, Factor: "roc", Frequency: "weekly", Every: 5,
		Top: 1, Weighting: "equal", Filter: "positive", FilterMA: 60, SafeAsset: "511010",
		CostBps: 5, From: "2018-01-01", To: "", Split: "2023-01-01",
	}
}

// Builtins 按固定顺序返回内置目录（每次返回新副本，调用方可随意修改）。不打“推荐”标签，好不好看卡片上的回测数字。
func Builtins() []Builtin {
	valuation, layered, signal := engine.CalibratedParams(), engine.LegacyCalibratedParams(), engine.CalibratedParams()
	allWeather := rotationDefaults()
	allWeather.Universe, allWeather.SafeAsset, allWeather.Factor, allWeather.Weighting, allWeather.Frequency, allWeather.Top =
		[]string{"510300", "511010", "518880"}, "", "sharpe", "inverse_vol", "monthly", 2
	dividendGrowth := rotationDefaults()
	dividendGrowth.Universe, dividendGrowth.Factor, dividendGrowth.Filter, dividendGrowth.Top =
		[]string{"510880", "159915", "588000"}, "slope_r2", "ma", 2
	sizeMomentum := rotationDefaults()
	return []Builtin{
		{
			Slug: "thermo-valuation", Name: "估值档持仓", Kind: KindThermo, Line: LineValuation, Params: &valuation,
			Formula:  "进便宜档 → 1；进昂贵档 → 0；其余维持；初始 0（engine.ValuationWeights）",
			Homeable: true, Copyable: true,
		},
		{
			Slug: "thermo-layered", Name: "估值底仓 + 温度计加减仓", Kind: KindThermo, Line: LineLayered, Params: &layered,
			Formula:  "clamp(底仓(估值档) + 最近信号方向 × 步长, 0, 1)（engine.LayeredWeights）",
			Homeable: true, Copyable: true,
		},
		{
			// 只作参照：position.rule 只有两种取值，没有对应的可存参数，所以不能复制、不能设为首页在用。
			Slug: "thermo-signal", Name: "温度计信号持仓", Kind: KindThermo, Line: LineSignal, Params: &signal,
			Summary: "出现正式底部信号满仓，出现顶部信号空仓",
			Formula: "BUY_DIP 且非观察级 → 1；SELL_PEAK → 0；其余维持",
		},
		{
			// 走条件择时引擎，和用户复制出来的“120 日均线”是同一套算法，两者可以直接比较（对照测试见 builtin_ma200_test.go）。
			Slug: "ma200", Name: "200 日均线择时", Kind: KindRule, Copyable: true,
			Summary: "沪深300 收盘价高于 200 日均线满仓，否则空仓",
			Formula: "close > SMA(close, 200) → 1，否则 0",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and", BuyRules: []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: 200}},
				SellLogic: "or", SellRules: []backtest.CustomRule{{Type: "price_ma", Op: "lt", Param1: 200}},
				ExecLag: 1,
			}),
		},
		// 以下 6 条原是 GET /api/custom-strategies 的内置模板（internal/web/custom_strategy.go），原样搬来；“越跌越买”去掉了“（推荐）”。
		{
			Slug: "phased-dip", Name: "越跌越买 · 分批建仓", Kind: KindRule, Copyable: true,
			Description: "大盘温度 ≤ 30° 或距 60 日高点回撤 ≥ 12% 时每次分批建仓 30%（间隔 5 日、再跌 4% 补仓），温度 ≥ 75° 分批止盈 50%",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "or",
				BuyRules: []backtest.CustomRule{
					{Type: "thermo", Op: "lte", Value: 30},
					{Type: "drawdown", Op: "lte", Param1: 60, Value: 12},
				},
				SellLogic: "or",
				SellRules: []backtest.CustomRule{
					{Type: "thermo", Op: "gte", Value: 75},
					{Type: "bias", Op: "gte", Param1: 20, Value: 10},
				},
				PositionPct: 1.0, BuyStepPct: 0.3, SellStepPct: 0.5, CooldownDays: 5, AddDropPct: 4, TrailingPct: 12,
			}),
		},
		{
			Slug: "turtle-breakout", Name: "海龟突破 + 移动止盈", Kind: KindRule, Copyable: true,
			Description: "收盘突破 20 日新高顺势进场，跌破 10 日新低或从高点回落 10% 移动止盈离场",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and", BuyRules: []backtest.CustomRule{{Type: "breakout", Op: "gt", Param1: 20}},
				SellLogic: "or", SellRules: []backtest.CustomRule{{Type: "breakout", Op: "lt", Param1: 10}},
				PositionPct: 1.0, BuyStepPct: 0.5, CooldownDays: 3, TrailingPct: 10,
			}),
		},
		{
			Slug: "dual-ma", Name: "经典双均线趋势跟踪", Kind: KindRule, Copyable: true,
			Description: "MA20 上穿 MA60 顺势买入，MA20 下穿 MA60 离场，配合 10% 移动止盈保护利润",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and", BuyRules: []backtest.CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 20, Param2: 60}},
				SellLogic: "or", SellRules: []backtest.CustomRule{{Type: "ma_cross", Op: "cross_down", Param1: 20, Param2: 60}},
				PositionPct: 1.0, TrailingPct: 10,
			}),
		},
		{
			Slug: "rsi-dip", Name: "RSI 超跌反弹波段", Kind: KindRule, Copyable: true,
			Description: "14 日 RSI 跌破 30 恐慌区买入，回升至 70 以上或触发 8% 止损离场",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and", BuyRules: []backtest.CustomRule{{Type: "rsi", Op: "lt", Param1: 14, Value: 30}},
				SellLogic: "or", SellRules: []backtest.CustomRule{{Type: "rsi", Op: "gt", Param1: 14, Value: 70}},
				PositionPct: 1.0, StopLossPct: 8,
			}),
		},
		{
			Slug: "thermo-val", Name: "大盘温度 + 估值双击择时", Kind: KindRule, Copyable: true,
			Description: "大盘温度 ≤ 25° 且估值分位 ≤ 35° 双低共振建仓，温度 ≥ 75° 或估值 ≥ 75° 止盈（可套用到任意宽基 ETF / 个股）",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and",
				BuyRules: []backtest.CustomRule{
					{Type: "thermo", Op: "lte", Value: 25},
					{Type: "valuation", Op: "lte", Value: 35},
				},
				SellLogic: "or",
				SellRules: []backtest.CustomRule{
					{Type: "thermo", Op: "gte", Value: 75},
					{Type: "valuation", Op: "gte", Value: 75},
				},
				PositionPct: 1.0,
			}),
		},
		{
			Slug: "macd-boll", Name: "MACD 金叉 + 站上 60 日均线", Kind: KindRule, Copyable: true,
			Description: "趋势过滤（站上 MA60）叠加 MACD 金叉共振进场，MACD 死叉或固定止损 7% 退出",
			Custom: customDefaults(backtest.CustomSpec{
				BuyLogic: "and",
				BuyRules: []backtest.CustomRule{
					{Type: "price_ma", Op: "gt", Param1: 60},
					{Type: "macd", Op: "cross_up"},
				},
				SellLogic: "or", SellRules: []backtest.CustomRule{{Type: "macd", Op: "cross_down"}},
				PositionPct: 1.0, StopLossPct: 7,
			}),
		},
		// 以下 3 条原是 web/src/RotationStrategy.tsx 的轮动模板。
		{Slug: "rotation-size-momentum", Name: "大小盘动量轮动", Kind: KindRotation, Copyable: true, Rotation: &sizeMomentum},
		{Slug: "rotation-all-weather", Name: "股债金全天候动量", Kind: KindRotation, Copyable: true, Rotation: &allWeather},
		{Slug: "rotation-dividend-growth", Name: "红利＋成长双轮驱动", Kind: KindRotation, Copyable: true, Rotation: &dividendGrowth},
	}
}

// LookupBuiltin 按 key（builtin:<slug>）查内置策略。
func LookupBuiltin(key string) (Builtin, bool) {
	slug, ok := strings.CutPrefix(key, KeyPrefixBuiltin)
	if !ok {
		return Builtin{}, false
	}
	for _, b := range Builtins() {
		if b.Slug == slug {
			return b, true
		}
	}
	return Builtin{}, false
}

// CustomTemplate 是旧接口 GET /api/custom-strategies 的 templates[] 元素（字段保留到 W7）。
type CustomTemplate struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Spec        backtest.CustomSpec `json:"spec"`
}

// CustomTemplates 返回原来的 6 个自定义模板（现在取自内置目录）。
func CustomTemplates() []CustomTemplate {
	var out []CustomTemplate
	for _, b := range Builtins() {
		if b.Kind == KindRule && b.Description != "" && b.Custom != nil {
			out = append(out, CustomTemplate{ID: b.TemplateID(), Name: b.Name, Description: b.Description, Spec: *b.Custom})
		}
	}
	return out
}
