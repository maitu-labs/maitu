// Package registry 是 v6 的策略注册表：一个信封、四种引擎（方案 v6 4.1–4.4 节，docs/strategy.md）。
//
// 对外只有一种对象 Strategy{key, kind, source, name, summary, spec, …}。物理存储不搬家：规则与轮动在 custom_strategy，
// 多因子在 multifactor_strategy，温度计参数在 param_set，内置策略只写在代码里（builtin.go），不入库。
// 本包只放纯函数：内置目录、白话 summary、specVersion / uses、回测摘要和 compare 的对齐算法；读写库与跑引擎在 internal/web/strategies.go。
//
// 注意：上层的 internal/strategy 是温度计“打分插件”（另一个概念），本包不依赖它。
package registry

import "encoding/json"

// 策略的引擎种类（决定用哪套引擎）。
const (
	KindThermo      = "thermo"      // 大盘择时：engine.Params（含 position.rule）+ backtest.Run
	KindRule        = "rule"        // 条件择时：backtest.CustomSpec（不含 Rotation）
	KindRotation    = "rotation"    // 轮动：backtest.RotationSpec
	KindMultiFactor = "multifactor" // 多因子：backtest.MultiFactorSpec
)

// 策略来源（决定能不能改、怎么标）。
const (
	SourceBuiltin = "builtin"
	SourceUser    = "user"
	SourceAI      = "ai"
)

// UsesThermo 是 uses 里“规则里引用了大盘温度或估值分位”的标记。
const UsesThermo = "thermo"

// Kinds 是全部引擎种类（界面上依次叫 大盘择时 / 条件择时 / 轮动 / 多因子）。
var Kinds = []string{KindThermo, KindRule, KindRotation, KindMultiFactor}

// KindLabel 返回引擎种类在界面上的名字。
func KindLabel(kind string) string {
	switch kind {
	case KindThermo:
		return "大盘择时"
	case KindRule:
		return "条件择时"
	case KindRotation:
		return "轮动"
	case KindMultiFactor:
		return "多因子"
	}
	return kind
}

// Target 是策略的标的：rule 是那一只证券或指数；rotation 是标的池；multifactor 是“全市场”；thermo 是沪深300。
type Target struct {
	Kind  string   `json:"kind"` // index | stock | fund | crypto | pool | market
	Code  string   `json:"code,omitempty"`
	Name  string   `json:"name"`
	Codes []string `json:"codes,omitempty"` // 轮动：标的池（含避险资产时在最后）
}

// Origin 是策略的来历。
type Origin struct {
	Type        string `json:"type,omitempty"` // template | copy | ai
	From        string `json:"from,omitempty"` // 复制来源 key
	Text        string `json:"text,omitempty"` // AI 生成时用户的原话（不可信内容，只展示）
	Model       string `json:"model,omitempty"`
	GeneratedAt string `json:"generatedAt,omitempty"`
	DataTo      string `json:"dataTo,omitempty"`
}

// Empty 报告来历是否为空。
func (o Origin) Empty() bool { return o == Origin{} }

// BacktestSummary 是策略库卡片上的回测摘要（strategy_stat 缓存）。没算出来时整个字段为 null，算了但数据不够时 available=false 并写原因。
// 比率都是小数（0.05 = 5%）；没有的值为 null，不写 0。
type BacktestSummary struct {
	Available    bool     `json:"available"`
	Reason       string   `json:"reason,omitempty"`
	From         string   `json:"from,omitempty"`
	To           string   `json:"to,omitempty"`
	Split        string   `json:"split,omitempty"`
	CAGR         *float64 `json:"cagr"`
	BenchCAGR    *float64 `json:"benchCagr"`
	OOSCAGR      *float64 `json:"oosCagr"`
	OOSBenchCAGR *float64 `json:"oosBenchCagr"`
	MaxDD        *float64 `json:"maxDD"`
	BenchMaxDD   *float64 `json:"benchMaxDD,omitempty"` // 大盘择时使用同次回测的沪深300买入持有线
	Trades       *int     `json:"trades"`
	Turnover     *float64 `json:"turnover"` // 年化单边换手（成交额 / 净值）
	Benchmark    string   `json:"benchmark,omitempty"`
	DataTo       string   `json:"dataTo,omitempty"`
	ComputedAt   string   `json:"computedAt,omitempty"`

	CheckError      string         `json:"checkError,omitempty"`
	EligiblePeriods *int           `json:"eligiblePeriods,omitempty"`
	DataVersion     string         `json:"dataVersion,omitempty"`
	IndexRows       map[string]int `json:"indexRows,omitempty"` // 自选基准和标的指数的本地覆盖行数
}

// Binding 是策略与模拟盘账户的绑定摘要。
type Binding struct {
	AccountID   int64   `json:"accountId"`
	AccountName string  `json:"accountName"`
	AllocPct    float64 `json:"allocPct"`
	Mode        string  `json:"mode"`
}

// Strategy 是对外唯一的策略对象（信封）。
type Strategy struct {
	Key         string           `json:"key"`
	Kind        string           `json:"kind"`
	KindLabel   string           `json:"kindLabel"`
	PresetID    string           `json:"presetId,omitempty"` // 多因子仍按内置选股原条件、原排序运行
	Source      string           `json:"source"`
	Name        string           `json:"name"`
	Summary     string           `json:"summary"`               // 服务端从 spec 确定性生成的一句白话
	Description string           `json:"description,omitempty"` // 内置模板原有的介绍
	Formula     string           `json:"formula,omitempty"`     // 仅内置：公式文本
	Execution   string           `json:"execution,omitempty"`   // 成交与成本口径，如“下一交易日收盘成交 · 单边万 5”
	Target      *Target          `json:"target"`
	Spec        json.RawMessage  `json:"spec,omitempty"` // 仅单条接口返回
	SpecVersion string           `json:"specVersion"`
	Uses        []string         `json:"uses"`
	Editable    bool             `json:"editable"`
	Copyable    bool             `json:"copyable"`
	Homeable    bool             `json:"homeable"` // 能否“设为首页在用”（仅 thermo）
	Hidden      bool             `json:"hidden"`
	Home        bool             `json:"home"`      // 是否首页在用（仅 thermo）
	HomeStale   bool             `json:"homeStale"` // 首页在用的是这条策略的上一版（保存后不自动切换）
	Origin      *Origin          `json:"origin"`
	Backtest    *BacktestSummary `json:"backtest"`
	Check       json.RawMessage  `json:"check"` // 体检（W4a）；没算过为 null
	Live        json.RawMessage  `json:"live"`  // 上线记录（W1b / W3）；未接入前为 null
	Bindings    []Binding        `json:"bindings"`
	Pending     bool             `json:"pending,omitempty"` // 摘要正在后台排队计算
	// PendingNote 是排队时的一句说明（v7-W5）：数据同步进行中时写“同步完自动计算”；平时为空。
	PendingNote string `json:"pendingNote,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}
