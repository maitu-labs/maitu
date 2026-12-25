// Package plugin 是插件清单与统一目录：每个插件声明名称、类型、版本、分类、UI模块挂载、能力与配置字段，
// Web 的插件中心按此渲染卡片、表单与商店详情。
package plugin

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
)

type Kind string

const (
	KindMetric     Kind = "metric_source"     // 指标数据源
	KindStock      Kind = "stock_source"      // 个股 / 场内基金日线源
	KindFund       Kind = "fund_source"       // 场外基金净值源
	KindNotifier   Kind = "notifier"          // 消息推送渠道
	KindDerived    Kind = "derived"           // 本地派生指标
	KindStrategy   Kind = "strategy"          // 策略模型
	KindBroker     Kind = "broker"            // 交易通道
	KindCrypto     Kind = "crypto_source"     // 加密货币行情源
	KindPrediction Kind = "prediction_source" // 预测市场源
	KindNews       Kind = "news_source"       // 实时新闻源
	KindMarket     Kind = "market_source"     // 非 A 股市场包（美股、港股等，协议 v2）
	KindDataset    Kind = "dataset_source"    // 宿主定义结构的专题数据集（涨停池、异动原因等，协议 v2）
)

var KindLabel = map[Kind]string{
	KindMetric: "指标数据源", KindStock: "个股与ETF行情", KindFund: "公募基金净值", KindNotifier: "消息通知渠道",
	KindDerived: "派生指标计算", KindStrategy: "量化策略模型", KindBroker: "实盘交易通道",
	KindCrypto: "加密货币行情", KindPrediction: "预测市场行情", KindNews: "实时新闻源",
	KindMarket: "海外市场行情", KindDataset: "专题数据集",
}

// 宿主协议版本（docs/plugin-protocol.md）。清单不写 protocolVersion 的插件按 v1 处理。
const (
	ProtocolV1  = 1
	ProtocolV2  = 2
	MaxProtocol = ProtocolV2 // 本主程序支持的最高协议版本
)

// v2Kinds 是只能由协议 v2 插件提供的类型。
var v2Kinds = map[Kind]bool{KindMarket: true, KindDataset: true}

type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Type     string `json:"type,omitempty"` // "" 文本 | number | bool
	Secret   bool   `json:"secret,omitempty"`
	Required bool   `json:"required,omitempty"`
}

type MetricDef struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Market  string `json:"market,omitempty"`
	LagDays int    `json:"lagDays,omitempty"`
	Note    string `json:"note,omitempty"`
}

type Manifest struct {
	Name         string      `json:"name"`
	Kind         Kind        `json:"kind"`
	Version      string      `json:"version"`
	Label        string      `json:"label"`
	Author       string      `json:"author,omitempty"`
	Category     string      `json:"category,omitempty"`    // a_share | notify | global | custom
	UIModule     string      `json:"uiModule,omitempty"`    // 启用后自动点亮的侧栏模块，如 crypto / predict
	Icon         string      `json:"icon,omitempty"`        // 图标标识
	Tags         []string    `json:"tags,omitempty"`        // 标签
	Recommended  bool        `json:"recommended,omitempty"` // 官方推荐核心包
	Runtime      string      `json:"runtime,omitempty"`     // go | binary | python
	Entry        string      `json:"entry,omitempty"`       // 脚本入口如 main.py
	Description  string      `json:"description,omitempty"`
	Metrics      []MetricDef `json:"metrics,omitempty"`
	Capabilities []string    `json:"capabilities,omitempty"`
	Config       []Field     `json:"config,omitempty"`
	Env          []string    `json:"env,omitempty"` // 允许从宿主继承的环境变量名
	Builtin      bool        `json:"builtin"`

	// 以下为协议 v2 字段，全部可省略；省略时与 v1 清单行为完全一致。
	ProtocolVersion int      `json:"protocolVersion,omitempty"` // 插件实现的协议版本：缺省或 1 为 v1，2 为 v2
	MinHostVersion  string   `json:"minHostVersion,omitempty"`  // 要求的最低主程序版本（语义化版本，如 1.9.0），缺省不限
	Provides        []Kind   `json:"provides,omitempty"`        // 同一进程挂载的全部角色，须包含 kind；缺省只有 kind
	Markets         []string `json:"markets,omitempty"`         // 覆盖的市场代码（大写，如 US、HK、CN），market_source 必填
	MaxBatch        int      `json:"maxBatch,omitempty"`        // quotes.snapshot / fundamentals.snapshot 单次最多代码数，缺省 50
	MaxConcurrency  int      `json:"maxConcurrency,omitempty"`  // 一个进程能同时处理几个请求，缺省 1（一次一个）
}

func (m Manifest) ID() string { return string(m.Kind) + "/" + m.Name }

// Protocol 返回清单声明的协议版本（缺省为 1）。
func (m Manifest) Protocol() int {
	if m.ProtocolVersion <= 0 {
		return ProtocolV1
	}
	return m.ProtocolVersion
}

// Roles 返回插件挂载的全部角色：主类型 kind 排第一，其后是 provides 中的其他角色（去重）。
func (m Manifest) Roles() []Kind {
	out := []Kind{m.Kind}
	for _, k := range m.Provides {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// HasRole 判断插件是否以 kind 角色挂载（主类型或 provides 之一）。
func (m Manifest) HasRole(kind Kind) bool { return slices.Contains(m.Roles(), kind) }

// HasMarket 判断插件是否声明覆盖某个市场。
func (m Manifest) HasMarket(market string) bool { return slices.Contains(m.Markets, market) }

// DefaultMaxBatch / MaxBatchLimit：批量报价与估值快照的单次代码数缺省值与上限。
const (
	DefaultMaxBatch = 50
	MaxBatchLimit   = 1000
)

// Batch 返回插件声明的批量上限（缺省 50）。
func (m Manifest) Batch() int {
	if m.MaxBatch <= 0 {
		return DefaultMaxBatch
	}
	return m.MaxBatch
}

// MaxConcurrencyLimit 是 maxConcurrency 的上限。
const MaxConcurrencyLimit = 16

// Concurrency 返回一个插件进程能同时处理几个请求（缺省 1；只对协议 v2 的插件生效）。
func (m Manifest) Concurrency() int {
	if m.Protocol() < ProtocolV2 {
		return 1
	}
	return max(m.MaxConcurrency, 1)
}

// ValidateID 只校验插件 ID 的名称与类型（还没拿到完整清单时用，如插件市场按索引条目安装）。
// 不检查协议 v2 字段：market_source / dataset_source 的条目在拿到 plugin.json 之前也能通过。
func ValidateID(kind Kind, name string) error {
	var errs []error
	if !validName(name) {
		errs = append(errs, fmt.Errorf("name %q 须为 1–40 个小写字母、数字、- 或 _", name))
	}
	if _, ok := KindLabel[kind]; !ok {
		errs = append(errs, fmt.Errorf("未知的插件类型 %q", kind))
	}
	return errors.Join(errs...)
}

func (m Manifest) Validate() error {
	var errs []error
	if !validName(m.Name) {
		errs = append(errs, fmt.Errorf("name %q 须为 1–40 个小写字母、数字、- 或 _", m.Name))
	}
	if _, ok := KindLabel[m.Kind]; !ok {
		errs = append(errs, fmt.Errorf("未知的插件类型 %q", m.Kind))
	}
	if m.Version == "" {
		errs = append(errs, errors.New("缺少 version"))
	}
	keys := map[string]bool{}
	for _, f := range m.Config {
		if f.Key == "" || keys[f.Key] {
			errs = append(errs, fmt.Errorf("配置字段 key %q 为空或重复", f.Key))
		}
		keys[f.Key] = true
	}
	for _, d := range m.Metrics {
		if d.ID == "" || strings.ContainsAny(d.ID, " /\\") {
			errs = append(errs, fmt.Errorf("指标 id %q 不合法", d.ID))
		}
	}
	for _, name := range m.Env {
		if name == "" || strings.ContainsAny(name, "=\x00") || strings.TrimSpace(name) != name {
			errs = append(errs, fmt.Errorf("环境变量名 %q 不合法", name))
		} else if strings.HasPrefix(strings.ToUpper(name), "MT_") {
			errs = append(errs, fmt.Errorf("环境变量名 %q 属于宿主 MT_ 命名空间，不能由插件清单申请", name))
		}
	}
	errs = append(errs, m.validateV2()...)
	return errors.Join(errs...)
}

// validateV2 校验协议 v2 字段的格式（与当前主程序版本无关；版本兼容性见 CheckHost）。
func (m Manifest) validateV2() []error {
	var errs []error
	switch {
	case m.ProtocolVersion < 0:
		errs = append(errs, fmt.Errorf("protocolVersion %d 不合法", m.ProtocolVersion))
	case m.ProtocolVersion > MaxProtocol:
		errs = append(errs, fmt.Errorf("插件使用协议 v%d，当前主程序最高支持 v%d，请先升级主程序", m.ProtocolVersion, MaxProtocol))
	}
	if m.MinHostVersion != "" {
		if _, ok := ParseVersion(m.MinHostVersion); !ok {
			errs = append(errs, fmt.Errorf("minHostVersion %q 须为语义化版本，如 1.9.0", m.MinHostVersion))
		}
	}
	v2 := m.Protocol() >= ProtocolV2
	if len(m.Provides) > 0 {
		seen := map[Kind]bool{}
		for _, k := range m.Provides {
			if _, ok := KindLabel[k]; !ok {
				errs = append(errs, fmt.Errorf("provides 中的类型 %q 未知", k))
			}
			if seen[k] {
				errs = append(errs, fmt.Errorf("provides 中的类型 %q 重复", k))
			}
			seen[k] = true
		}
		if !seen[m.Kind] {
			errs = append(errs, fmt.Errorf("provides 须包含主类型 kind %q", m.Kind))
		}
		if !v2 {
			errs = append(errs, errors.New("provides 需要 protocolVersion 2"))
		}
	}
	for _, k := range m.Roles() {
		if v2Kinds[k] && !v2 {
			errs = append(errs, fmt.Errorf("%s 类型需要 protocolVersion 2", k))
		}
	}
	seenMarket := map[string]bool{}
	for _, mk := range m.Markets {
		if !validMarket(mk) || seenMarket[mk] {
			errs = append(errs, fmt.Errorf("markets 中的市场代码 %q 须为 2–8 个大写字母且不重复", mk))
		}
		seenMarket[mk] = true
	}
	if len(m.Markets) > 0 && !v2 {
		errs = append(errs, errors.New("markets 需要 protocolVersion 2"))
	}
	if m.HasRole(KindMarket) && len(m.Markets) == 0 {
		errs = append(errs, errors.New("market_source 插件须在 markets 中声明覆盖的市场"))
	}
	if m.MaxBatch < 0 || m.MaxBatch > MaxBatchLimit {
		errs = append(errs, fmt.Errorf("maxBatch %d 须在 0–%d 之间", m.MaxBatch, MaxBatchLimit))
	}
	if m.MaxConcurrency < 0 || m.MaxConcurrency > MaxConcurrencyLimit {
		errs = append(errs, fmt.Errorf("maxConcurrency %d 须在 0–%d 之间", m.MaxConcurrency, MaxConcurrencyLimit))
	}
	return errs
}

func validMarket(s string) bool {
	if len(s) < 2 || len(s) > 8 {
		return false
	}
	for _, c := range s {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

func validName(s string) bool {
	if len(s) == 0 || len(s) > 40 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

var (
	mu      sync.RWMutex
	catalog = map[string]Manifest{}
)

func Register(m Manifest) error {
	if m.Label == "" {
		m.Label = m.Name
	}
	if err := m.Validate(); err != nil {
		return fmt.Errorf("插件 %s：%w", m.Name, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := catalog[m.ID()]; dup {
		return fmt.Errorf("插件 %s 重复登记", m.ID())
	}
	catalog[m.ID()] = m
	return nil
}

// Upsert 动态登记或更新插件清单（供插件市场安装/升级使用）。
func Upsert(m Manifest) error {
	if m.Label == "" {
		m.Label = m.Name
	}
	if err := m.Validate(); err != nil {
		return fmt.Errorf("插件 %s：%w", m.Name, err)
	}
	mu.Lock()
	defer mu.Unlock()
	catalog[m.ID()] = m
	return nil
}

// Unregister 从目录中移除插件清单。
func Unregister(id string) {
	mu.Lock()
	defer mu.Unlock()
	delete(catalog, id)
}

func MustRegister(m Manifest) {
	m.Builtin = true
	if m.Version == "" {
		m.Version = "builtin"
	}
	if err := Register(m); err != nil {
		panic(err)
	}
}

func All() []Manifest {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Manifest, 0, len(catalog))
	for _, m := range catalog {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

func Get(kind Kind, name string) (Manifest, bool) {
	mu.RLock()
	defer mu.RUnlock()
	m, ok := catalog[string(kind)+"/"+name]
	return m, ok
}

func ValidateConfig(fields []Field, cfg map[string]string) error {
	for _, f := range fields {
		if f.Required && strings.TrimSpace(cfg[f.Key]) == "" {
			return fmt.Errorf("缺少必填项：%s", f.Label)
		}
	}
	return nil
}

const MaskPrefix = "••••"

func Mask(fields []Field, cfg map[string]string) map[string]string {
	out := make(map[string]string, len(cfg))
	maps.Copy(out, cfg)
	for _, f := range fields {
		if v := cfg[f.Key]; f.Secret && v != "" {
			tail := ""
			if r := []rune(v); len(r) > 8 {
				tail = string(r[len(r)-4:])
			}
			out[f.Key] = MaskPrefix + tail
		}
	}
	return out
}

func Merge(fields []Field, old, submitted map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range fields {
		v := strings.TrimSpace(submitted[f.Key])
		if f.Secret && (v == "" || strings.HasPrefix(v, MaskPrefix)) {
			v = old[f.Key]
		}
		if v != "" {
			out[f.Key] = v
		}
	}
	return out
}

func Scrub(fields []Field, cfg map[string]string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, f := range fields {
		if v := cfg[f.Key]; f.Secret && len(v) >= 4 {
			msg = strings.ReplaceAll(msg, v, "***")
			msg = strings.ReplaceAll(msg, url.QueryEscape(v), "***")
			if u, perr := url.Parse(v); perr == nil && u.Host != "" {
				// 地址里真正的密钥是查询参数的值或路径最后一段；对方的错误文字可能只提这一截。
				parts := []string{u.RawQuery, u.Path[strings.LastIndex(u.Path, "/")+1:]}
				for _, vs := range u.Query() {
					parts = append(parts, vs...)
				}
				for _, part := range parts {
					if len(part) >= 8 {
						msg = strings.ReplaceAll(msg, part, "***")
					}
				}
			}
		}
	}
	return errors.New(msg)
}
