// Package config 定义应用配置结构与默认值。
// 支持零配置启动（配置持久化在 SQLite app_config 表，可在 Web 设置页可视化修改）；
// 同时兼容旧版 config.yaml：若存在且库内尚无配置，启动时自动一次性导入数据库。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Listen            string   `yaml:"listen" json:"listen"`
	AllowedHosts      []string `yaml:"allowed_hosts" json:"allowedHosts,omitempty"`
	DBPath            string   `yaml:"db_path" json:"dbPath"`
	TickDBPath        string   `yaml:"tick_db_path" json:"tickDbPath"` // 高频盘口快照独立 SQLite 路径；为空则由 db_path 自动推导（*-tick.db）
	AdminPasswordHash string   `yaml:"admin_password_hash" json:"-"`   // 密码哈希单独存库，绝不通过 /api/config 暴露
	// HTTPProxy 仅用于需要代理的出站请求（如 Telegram、海外交易所），A股数据源默认直连。
	HTTPProxy string `yaml:"http_proxy" json:"httpProxy"`
	// 未配置时允许在打开系统菜单或手动检查插件更新时查询主程序正式版。
	DisableUpdateCheck bool `yaml:"disable_update_check" json:"disableUpdateCheck"`
	// BackfillStart 是全量回填的起始日期。
	BackfillStart string  `yaml:"backfill_start" json:"backfillStart"`
	Sources       Sources `yaml:"sources" json:"sources"`
	Stocks        Stocks  `yaml:"stocks" json:"stocks"`
	Funds         Funds   `yaml:"funds" json:"funds"`
	// Plugins 是外部进程插件。可执行文件与参数只能由本机导入或 CLI 配置（Web 只读，防止任意命令执行）。
	Plugins    []Plugin   `yaml:"plugins" json:"plugins"`
	Crypto     Crypto     `yaml:"crypto" json:"crypto"`
	News       News       `yaml:"news" json:"news"`
	Polymarket Polymarket `yaml:"polymarket" json:"polymarket"`
	AI         AI         `yaml:"ai" json:"ai"`
	// Realtime 是 A 股盘中行情引擎（V9b）的频率与上限；零值用默认值。
	Realtime       Realtime `yaml:"realtime" json:"realtime"`
	newsConfigured bool
}

// AI 是投研模型（OpenAI 兼容 /chat/completions）配置。
// APIKey 不参与 JSON 序列化：主配置 JSON 会原样返回给前端，密钥单独存库（app_config key='ai_secret'），
// 由 store.LoadAppConfig 回填、仅在显式保存密钥时写入，避免任何整份配置往返把密钥泄漏或覆盖。
type AI struct {
	APIKeyReadFailed bool `yaml:"-" json:"-"` // 读取失败时可启动，但不能把旧密钥当作未设置

	Enabled      bool    `yaml:"enabled" json:"enabled"`
	Provider     string  `yaml:"provider" json:"provider"` // 恒为 custom（或空）：通用 OpenAI 兼容接口，见 AIProviders
	BaseURL      string  `yaml:"base_url" json:"baseUrl"`
	Model        string  `yaml:"model" json:"model"`
	APIKey       string  `yaml:"api_key" json:"-"`
	TimeoutSec   int     `yaml:"timeout_sec" json:"timeoutSec"`
	Temperature  float64 `yaml:"temperature" json:"temperature"`
	MaxToolSteps int     `yaml:"max_tool_steps" json:"maxToolSteps"`
	DailyLimit   int     `yaml:"daily_limit" json:"dailyLimit"`
	UseProxy     bool    `yaml:"use_proxy" json:"useProxy"` // 经 http_proxy（未填时读系统代理环境变量）访问
	// Thinking 是思考档位：off（默认，明确关闭）| low | medium | high | auto（不发任何思考参数，跟随服务商默认）。
	// 只用于需要推理的位置（见 internal/ai/thinking.go）；其他位置固定关闭。
	Thinking string `yaml:"thinking" json:"thinking"`
	// ExtraBody 是附加请求参数（JSON 对象文本），合并进每次请求体，作为服务商特有参数的兜底；不能覆盖关键字段。
	ExtraBody string `yaml:"extra_body" json:"extraBody"`
}

// AIThinkingLevels 是思考档位的合法取值（空串按 off 处理）。
var AIThinkingLevels = []string{"off", "low", "medium", "high", "auto"}

// AIExtraBodyMax 是附加请求参数的最大字节数。
const AIExtraBodyMax = 2048

// AIReservedBodyKeys 是附加请求参数不能覆盖的关键字段（由程序自己管理）。
var AIReservedBodyKeys = []string{"model", "messages", "tools", "tool_choice", "functions", "function_call", "stream", "stream_options", "n", "max_tokens", "max_completion_tokens"}

// ParseAIExtraBody 校验并解析附加请求参数：只能是 JSON 对象、不超过 AIExtraBodyMax 字节、不含关键字段。空串返回 nil。
func ParseAIExtraBody(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if len(raw) > AIExtraBodyMax {
		return nil, fmt.Errorf("ai.extraBody 不能超过 %d 字节", AIExtraBodyMax)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return nil, errors.New("ai.extraBody 须为 JSON 对象，例如 {\"enable_thinking\": false}")
	}
	for _, key := range AIReservedBodyKeys {
		if _, ok := out[key]; ok {
			return nil, fmt.Errorf("ai.extraBody 不能包含 %s（由程序管理）", key)
		}
	}
	return out, nil
}

// AIProviders 是 provider 的合法取值。v4 决策 D3：只做通用 OpenAI 兼容接口，不预置任何厂商，
// 接口地址、模型 id 与密钥都由用户自己填写；保存一律写 custom。
// 旧版本存下的服务商预设标识（任意小写字母、数字、- 与 _ 组成的短标识）读入时归为 custom，不再按厂商区分。
var AIProviders = []string{"", "custom"}

var legacyAIProvider = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// DefaultAI 返回 AI 配置默认值（默认关闭，未配置时回退旧环境变量 MT_RESEARCH_AI_*）。
func DefaultAI() AI {
	return AI{TimeoutSec: 60, Temperature: 0.2, MaxToolSteps: 8, DailyLimit: 100, Thinking: "off"}
}

// Normalize 补全默认值并校验地址：须为不带账号口令的 http/https URL。
func (a *AI) Normalize() error {
	a.Provider = strings.ToLower(strings.TrimSpace(a.Provider))
	if !slices.Contains(AIProviders, a.Provider) {
		if !legacyAIProvider.MatchString(a.Provider) {
			return fmt.Errorf("ai.provider 不支持：%q（只支持通用 OpenAI 兼容接口，填 custom 或留空）", a.Provider)
		}
		a.Provider = "custom"
	}
	a.BaseURL = strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	a.Model = strings.TrimSpace(a.Model)
	a.APIKey = strings.TrimSpace(a.APIKey)
	if a.BaseURL != "" {
		if err := ValidateAIBaseURL(a.BaseURL); err != nil {
			return err
		}
	}
	if a.TimeoutSec <= 0 {
		a.TimeoutSec = 60
	}
	if a.TimeoutSec > 600 {
		return errors.New("ai.timeoutSec 不能超过 600 秒")
	}
	if a.Temperature < 0 || a.Temperature > 2 {
		return errors.New("ai.temperature 须在 0–2 之间")
	}
	if a.MaxToolSteps <= 0 {
		a.MaxToolSteps = 8
	}
	if a.MaxToolSteps > 20 {
		return errors.New("ai.maxToolSteps 不能超过 20")
	}
	if a.DailyLimit <= 0 {
		a.DailyLimit = 100
	}
	if a.DailyLimit > 100000 {
		return errors.New("ai.dailyLimit 不能超过 100000")
	}
	a.Thinking = strings.ToLower(strings.TrimSpace(a.Thinking))
	if a.Thinking == "" {
		a.Thinking = "off"
	}
	if !slices.Contains(AIThinkingLevels, a.Thinking) {
		return fmt.Errorf("ai.thinking 只能是 %s 之一", strings.Join(AIThinkingLevels, " / "))
	}
	a.ExtraBody = strings.TrimSpace(a.ExtraBody)
	if _, err := ParseAIExtraBody(a.ExtraBody); err != nil {
		return err
	}
	return nil
}

// ValidateAIBaseURL 校验模型服务地址：http/https、有主机、不含账号口令、不带查询串。
func ValidateAIBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("ai.baseUrl 须为 http/https 地址（不含账号口令与查询参数），如 https://example.com/v1（OpenAI 兼容接口，通常以 /v1 结尾）")
	}
	return nil
}

type News struct {
	Enabled   bool          `yaml:"enabled" json:"enabled"`
	Sources   []string      `yaml:"sources" json:"sources"`
	Retention NewsRetention `yaml:"retention" json:"retention"`
	Proxy     bool          `yaml:"proxy" json:"proxy"`
	Push      NewsPush      `yaml:"push" json:"push"`
	Notify    NewsNotify    `yaml:"notify" json:"notify"`
	LLMTags   bool          `yaml:"llmTags" json:"llmTags"`
}

// MarkNewsConfigured 保留数据库或显式配置中的 enabled=false。
func (c *Config) MarkNewsConfigured() { c.newsConfigured = true }

type NewsRetention struct {
	DefaultDays      int `yaml:"default_days" json:"defaultDays"`
	ImportantDays    int `yaml:"important_days" json:"importantDays"`
	AnnouncementDays int `yaml:"announcement_days" json:"announcementDays"`
}

// NewsPush 是突发新闻推送设置。默认关闭；旧配置没有该键时按默认阈值处理，不会因此开启推送。
// DryRun 只打印不发送，仅供测试与副本验证使用。
type NewsPush struct {
	Enabled              bool   `yaml:"enabled" json:"enabled"`
	MinImportance        int    `yaml:"min_importance" json:"minImportance"`
	WatchedMinImportance int    `yaml:"watched_min_importance" json:"watchedMinImportance"`
	QuietStart           string `yaml:"quiet_start" json:"quietStart"`
	QuietEnd             string `yaml:"quiet_end" json:"quietEnd"`
	DryRun               bool   `yaml:"dry_run" json:"dryRun,omitempty"`
}

// Normalized 补全阈值默认值（全局 3 分、关联自选持仓 2 分），不改变开关状态。
func (p NewsPush) Normalized() NewsPush {
	if p.MinImportance <= 0 || p.MinImportance > 3 {
		p.MinImportance = 3
	}
	if p.WatchedMinImportance <= 0 || p.WatchedMinImportance > 3 {
		p.WatchedMinImportance = 2
	}
	p.QuietStart = strings.TrimSpace(p.QuietStart)
	p.QuietEnd = strings.TrimSpace(p.QuietEnd)
	return p
}

var newsQuietPattern = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

// 后台采集开关（crypto.collect、polymarket.collect）：留空跟随功能模块开关（模块关着就不请求、不写库）。
const (
	CollectOn  = "on"  // 模块关着也采集
	CollectOff = "off" // 一直不采集
)

func normalizeCollect(key string, v *string) error {
	s := strings.ToLower(strings.TrimSpace(*v))
	if s == "auto" {
		s = ""
	}
	if s != "" && s != CollectOn && s != CollectOff {
		return fmt.Errorf("%s 仅支持 auto（跟随模块开关）/on/off：%q", key, *v)
	}
	*v = s
	return nil
}

// Polymarket 是预测市场数据配置。Source 为空时不同步。
type Polymarket struct {
	Collect     string   `yaml:"collect" json:"collect"`          // 后台采集：留空跟随模块开关，on 一直采，off 不采
	Source      string   `yaml:"source" json:"source"`            // 数据插件名，目前只有 polymarket
	Series      []string `yaml:"series" json:"series"`            // 同步的周期性系列，如 btc-up-or-down-15m
	HistoryDays int      `yaml:"history_days" json:"historyDays"` // 系列已结算事件首次回溯天数，默认 14
	EveryMin    int      `yaml:"every_min" json:"everyMin"`       // 同步间隔（分钟），默认 10
	Proxy       bool     `yaml:"proxy" json:"proxy"`              // 经 http_proxy 访问
	Book        PMBook   `yaml:"book" json:"book"`
	Strategy    PMStrat  `yaml:"strategy" json:"strategy"`
}

// PMStrat 是策略配置。Shadow 为 true 时在盘口采集的每一轮计算短期涨跌盘的公允概率，只记录信号、不下单（需要启用 book）。
type PMStrat struct {
	Shadow  bool    `yaml:"shadow" json:"shadow"`
	MinEdge float64 `yaml:"min_edge" json:"minEdge"` // 记录信号的最小预期收益（每股美元，已扣手续费），默认 0.03
	DF      float64 `yaml:"df" json:"df"`            // Student-t 自由度（0 为正态；推荐 6 启用厚尾校准，缓解尾部过自信）
}

// PMBook 是盘口采集配置：EveryMs 为 0 时不采集。
type PMBook struct {
	EveryMs  int      `yaml:"every_ms" json:"everyMs"`   // 采集间隔（毫秒），如 2500
	Levels   int      `yaml:"levels" json:"levels"`      // 每边保存的档数，默认 10
	KeepDays int      `yaml:"keep_days" json:"keepDays"` // 保留天数，默认 14
	Series   []string `yaml:"series" json:"series"`      // 采集的系列，默认与 series 相同
	WS       bool     `yaml:"ws" json:"ws"`              // 启用 WebSocket 实时盘口与币安现货推送（断线自动回退 REST）
}

// Crypto 是加密货币行情配置。Sources 按顺序回退；为空时不同步。
type Crypto struct {
	Collect  string                    `yaml:"collect" json:"collect"` // 后台采集：留空跟随模块开关，on 一直采，off 不采
	Sources  []string                  `yaml:"sources" json:"sources"`
	Primary  string                    `yaml:"primary" json:"primary"`
	Symbols  []string                  `yaml:"symbols" json:"symbols"`    // 统一写法，如 BTCUSDT
	History  map[string]int            `yaml:"history" json:"history"`    // 周期 → 首次回填的天数，如 {1d: 3000, 1h: 730}
	EveryMin int                       `yaml:"every_min" json:"everyMin"` // 同步间隔（分钟），默认 15
	Proxy    bool                      `yaml:"proxy" json:"proxy"`        // 经 http_proxy 访问（大陆网络连不上币安等）
	Options  map[string]map[string]any `yaml:"options" json:"options"`
	Perp     CryptoPerp                `yaml:"perp" json:"perp"` // X2 永续合约行情与同步，默认关闭
}

// CryptoPerp 是 X2 永续合约配置。Enabled 默认 false；旧配置缺该键时按关闭处理，不对外请求。
// 只读行情：K 线（market='perp'）、资金费率与持仓量历史，不做任何交易接口。
type CryptoPerp struct {
	Enabled     bool           `yaml:"enabled" json:"enabled"`
	Venues      []string       `yaml:"venues" json:"venues"`            // 交易所顺序：okx / binance
	Symbols     []string       `yaml:"symbols" json:"symbols"`          // 统一写法，如 BTCUSDT
	History     map[string]int `yaml:"history" json:"history"`          // 周期 → 首次回填天数
	FundingDays int            `yaml:"funding_days" json:"fundingDays"` // 资金费率回填天数
	OIPeriod    string         `yaml:"oi_period" json:"oiPeriod"`       // 持仓量粒度：5m / 1H / 1D
	OIDays      int            `yaml:"oi_days" json:"oiDays"`           // 持仓量回填天数（受 OKX rubik 窗口限制）
}

// Plugin 是一个外部进程插件：dir 下须有 plugin.json 清单，进程以 dir 为工作目录启动。
type Plugin struct {
	Dir      string            `yaml:"dir" json:"dir"`
	Command  []string          `yaml:"command" json:"command"`                        // 可执行文件与参数，如 [python, -I, main.py]
	TimeoutS int               `yaml:"timeout_s" json:"timeoutS"`                     // 单次调用超时（秒），默认 60
	PoolSize int               `yaml:"pool_size,omitempty" json:"poolSize,omitempty"` // 并发进程数，0 使用宿主默认值
	Config   map[string]string `yaml:"config" json:"config"`                          // 下发给插件的配置（Web 上修改后以数据库为准）
	Disabled bool              `yaml:"disabled" json:"disabled"`
}

// Funds 是场外基金净值数据源配置（只同步自选基金）。
type Funds struct {
	Sources []string `yaml:"sources" json:"sources"`
}

// Stocks 是个股 / 场内基金日线数据源配置。Sources 按顺序回退；为空时不同步（本地已有数据仍可用）。
type Stocks struct {
	Sources     []string                  `yaml:"sources" json:"sources"`
	FundSources []string                  `yaml:"fund_sources" json:"fundSources"` // 场内基金单独的数据源顺序，为空同 sources
	SkipFunds   bool                      `yaml:"skip_funds" json:"skipFunds"`     // 不同步场内基金日线（由外部脚本导入等）
	Source      string                    `yaml:"source" json:"source,omitempty"`  // 兼容旧配置：单个数据源
	Concurrency int                       `yaml:"concurrency" json:"concurrency"`
	Options     map[string]map[string]any `yaml:"options" json:"options"` // 插件名 → 插件专属配置
}

// SourceList 返回去重后的数据源顺序（兼容旧的 source 字段）。
func (s Stocks) SourceList() []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range append([]string{s.Source}, s.Sources...) {
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

type Sources struct {
	// Enabled 为空表示启用全部内置插件。
	Enabled []string `yaml:"enabled" json:"enabled"`
	// Routes：指标 ID → 数据源优先级列表；未配置的指标按"所有声明提供它的插件"路由。
	Routes map[string][]string `yaml:"routes" json:"routes"`
	// Options：插件名 → 插件专属配置。
	Options map[string]map[string]any `yaml:"options" json:"options"`
}

// Default 返回开箱即用的零配置默认参数（所有默认值均在 Web 设置页白盒可观测）。
func Default() *Config {
	return &Config{
		Listen:        "127.0.0.1:8080",
		DBPath:        "data/mt.db",
		BackfillStart: "2005-01-01",
		Sources: Sources{
			Enabled: []string{"eastmoney", "csindex"},
			Routes: map[string][]string{
				"cn.hs300.close":       {"csindex", "eastmoney"},
				"cn.hs300.tr_close":    {"csindex"},
				"cn.hs300.pe_ttm":      {"csindex"},
				"cn.bond.y10":          {"eastmoney"},
				"cn.csiall.amount":     {"csindex"},
				"cn.margin.buy_amount": {"eastmoney"},
				"cn.market.float_mv":   {"eastmoney"},
				"cn.csiall.turnover":   {},
				"cn.market.amount":     {},
			},
			Options: map[string]map[string]any{},
		},
		Stocks: Stocks{
			Sources:     []string{"tdx", "stockdb", "tencent"},
			FundSources: []string{"tdx", "tencent"},
			Concurrency: 4,
			Options: map[string]map[string]any{
				"tdx":     {"connections": 4},
				"stockdb": {"url": "http://127.0.0.1:7899"},
				"tencent": {"interval_ms": 400},
			},
		},
		Funds: Funds{Sources: []string{"eastmoney"}},
		Crypto: Crypto{
			Sources:  []string{"binance", "okx"},
			Symbols:  []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "XRPUSDT"},
			History:  map[string]int{"1d": 3000, "1h": 730, "15m": 180, "5m": 30, "1m": 14},
			EveryMin: 15,
			Options:  map[string]map[string]any{},
		},
		News: News{Enabled: true, Sources: []string{"eastmoney_101", "eastmoney_102", "sina_724", "wallstreetcn", "ths_724", "eastmoney_notice", "okx_announce", "coindesk_rss", "cointelegraph_rss", "cls_telegraph"}, Retention: NewsRetention{DefaultDays: 7, ImportantDays: 365, AnnouncementDays: 365}, Push: NewsPush{MinImportance: 3, WatchedMinImportance: 2}, Notify: DefaultNewsNotify()},
		Polymarket: Polymarket{
			Source:      "polymarket",
			Series:      []string{"btc-up-or-down-5m", "btc-up-or-down-15m", "btc-up-or-down-hourly", "eth-up-or-down-5m", "eth-up-or-down-15m", "eth-up-or-down-hourly"},
			HistoryDays: 14,
			EveryMin:    10,
			Book:        PMBook{EveryMs: 2500, Levels: 10, KeepDays: 14, WS: true},
			Strategy:    PMStrat{Shadow: true, MinEdge: 0.03, DF: 6},
		},
		AI: DefaultAI(),
	}
}

// ParseProxy 校验非空出站代理。错误中不能带原始 URL 或凭据。
func ParseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || (u.Port() != "" && !validPort(u.Port())) ||
		(u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
		return nil, errors.New("代理地址须包含 http、https、socks5 或 socks5h 协议和主机，端口范围为 1 到 65535")
	}
	return u, nil
}

func validPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0
}

// ValidateListen 检查监听地址和端口，供启动与保存共用。
func ValidateListen(addr string) error {
	if _, port, err := net.SplitHostPort(addr); err != nil || !validPort(port) {
		return errors.New("监听端口须为 1 到 65535 的整数")
	}
	return nil
}

// ValidateNetwork 只校验本次修改的网络字段，允许逐项修正旧库。导入时传 nil 全量校验。
func (c *Config) ValidateNetwork(prev *Config) error {
	if prev == nil || c.Listen != prev.Listen {
		if err := ValidateListen(c.Listen); err != nil {
			return err
		}
	}
	if c.HTTPProxy != "" && (prev == nil || c.HTTPProxy != prev.HTTPProxy) {
		_, err := ParseProxy(c.HTTPProxy)
		return err
	}
	return nil
}

// Normalize 补全缺省字段并校验合法性。
func (c *Config) Normalize() error {
	c.HTTPProxy = strings.TrimSpace(c.HTTPProxy)
	c.Listen = strings.TrimSpace(c.Listen)
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8080"
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return errors.New("监听地址须为 host:port，例如 127.0.0.1:8080")
	}
	for i, host := range c.AllowedHosts {
		c.AllowedHosts[i] = NormalizeHost(host)
		if c.AllowedHosts[i] == "" {
			return errors.New("allowed_hosts 须填写主机名或 IP 地址")
		}
	}
	if c.DBPath == "" {
		c.DBPath = "data/mt.db"
	}
	if c.BackfillStart == "" {
		c.BackfillStart = "2005-01-01"
	}
	if _, err := time.Parse("2006-01-02", c.BackfillStart); err != nil {
		return fmt.Errorf("backfill_start: %w", err)
	}
	if err := normalizeCollect("crypto.collect", &c.Crypto.Collect); err != nil {
		return err
	}
	if err := normalizeCollect("polymarket.collect", &c.Polymarket.Collect); err != nil {
		return err
	}
	if c.Polymarket.Strategy.DF < 0 || (c.Polymarket.Strategy.DF > 0 && c.Polymarket.Strategy.DF <= 2) {
		return errors.New("polymarket.strategy.df 须为 0（正态）或 > 2（Student-t 厚尾，推荐 5–8）")
	}
	if c.Polymarket.Strategy.MinEdge < 0 || c.Polymarket.Strategy.MinEdge > 0.5 {
		return errors.New("polymarket.strategy.min_edge 须在 0–0.5 之间")
	}
	if c.Polymarket.Book.EveryMs < 0 {
		return errors.New("polymarket.book.every_ms 不能为负")
	}
	if c.Polymarket.Book.Levels <= 0 {
		c.Polymarket.Book.Levels = 10
	}
	if c.Polymarket.Book.KeepDays <= 0 {
		c.Polymarket.Book.KeepDays = 14
	}
	if c.Polymarket.HistoryDays <= 0 {
		c.Polymarket.HistoryDays = 14
	}
	if c.Polymarket.EveryMin <= 0 {
		c.Polymarket.EveryMin = 10
	}
	if c.Crypto.EveryMin <= 0 {
		c.Crypto.EveryMin = 15
	}
	if c.Stocks.Concurrency <= 0 {
		c.Stocks.Concurrency = 4
	}
	if c.Sources.Routes == nil {
		c.Sources.Routes = map[string][]string{}
	}
	if c.Sources.Options == nil {
		c.Sources.Options = map[string]map[string]any{}
	}
	if c.Stocks.Options == nil {
		c.Stocks.Options = map[string]map[string]any{}
	}
	if c.Crypto.History == nil {
		c.Crypto.History = map[string]int{}
	}
	if c.Crypto.Options == nil {
		c.Crypto.Options = map[string]map[string]any{}
	}
	switch strings.ToLower(strings.TrimSpace(c.Crypto.Primary)) {
	case "", "auto":
		c.Crypto.Primary = "auto"
	case "okx", "binance":
		c.Crypto.Primary = strings.ToLower(strings.TrimSpace(c.Crypto.Primary))
	default:
		return fmt.Errorf("crypto.primary 仅支持 auto/okx/binance：%q", c.Crypto.Primary)
	}
	if c.Crypto.Perp.Enabled {
		p := &c.Crypto.Perp
		if len(p.Venues) == 0 {
			p.Venues = []string{"okx"}
		}
		for _, v := range p.Venues {
			if v != "okx" && v != "binance" {
				return fmt.Errorf("crypto.perp.venues 仅支持 okx/binance：%q", v)
			}
		}
		if len(p.Symbols) == 0 {
			p.Symbols = []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
		}
		if len(p.History) == 0 {
			p.History = map[string]int{"1h": 180, "1d": 1000}
		}
		for iv, days := range p.History {
			if days <= 0 {
				return fmt.Errorf("crypto.perp.history[%s] 须大于 0", iv)
			}
		}
		if p.FundingDays <= 0 {
			p.FundingDays = 180
		}
		switch strings.ToLower(p.OIPeriod) {
		case "", "1h":
			p.OIPeriod = "1H"
		case "5m":
			p.OIPeriod = "5m"
		case "1d":
			p.OIPeriod = "1D"
		default:
			return errors.New("crypto.perp.oi_period 须为 5m/1H/1D")
		}
		if p.OIDays <= 0 {
			p.OIDays = 30
		}
		if maxDays := map[string]int{"5m": 2, "1H": 30, "1D": 180}[p.OIPeriod]; p.OIDays > maxDays {
			return fmt.Errorf("crypto.perp.oi_days %s 粒度最多 %d 天（OKX rubik 窗口限制）", p.OIPeriod, maxDays)
		}
	}
	if c.News.Retention.DefaultDays <= 0 {
		c.News.Retention.DefaultDays = 7
	}
	if c.News.Retention.ImportantDays <= 0 {
		c.News.Retention.ImportantDays = 365
	}
	if c.News.Retention.AnnouncementDays <= 0 {
		c.News.Retention.AnnouncementDays = 365
	}
	c.News.Push = c.News.Push.Normalized()
	for _, quiet := range []string{c.News.Push.QuietStart, c.News.Push.QuietEnd} {
		if quiet != "" && !newsQuietPattern.MatchString(quiet) {
			return errors.New("news.push 静默时间须为 HH:MM")
		}
	}
	if c.News.Notify.Thresholds == nil {
		c.News.Notify = DeriveNewsNotify(c.News.Push)
	}
	c.News.Notify = c.News.Notify.Normalized()
	for _, quiet := range []string{c.News.Notify.QuietStart, c.News.Notify.QuietEnd} {
		if quiet != "" && !newsQuietPattern.MatchString(quiet) {
			return errors.New("news.notify 免打扰时间须为 HH:MM")
		}
	}
	if err := c.AI.Normalize(); err != nil {
		return err
	}
	if c.News.Sources == nil && !c.newsConfigured {
		c.News.Enabled = true
		c.News.Sources = append([]string(nil), Default().News.Sources...)
	}
	return nil
}

// NormalizeHost 校验不含端口的主机名或 IP，并统一比较形式。
func NormalizeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return ""
			}
		}
	}
	return host
}

// AccessURL 返回从手机等其他设备打开本站用的地址（末尾不带 /），推送里的链接用它拼；没有可用的地址时返回空串。
//   - 允许的主机名里第一个域名：按 https（域名都经反向代理接入，见 docs/deploy.md）；
//     只在局域网里用的名字（没有点，或以 .local / .lan / .internal / .home / .arpa 结尾）不知道协议和端口，跳过；
//   - 否则监听地址是具体的非回环 IP 时：http://IP:端口。
func (c *Config) AccessURL() string {
	for _, name := range c.AllowedHosts {
		host := NormalizeHost(name)
		if host == "" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
			continue
		}
		switch host[strings.LastIndex(host, ".")+1:] {
		case "local", "lan", "internal", "home", "arpa", "localhost":
			continue
		}
		return "https://" + host
	}
	host, port, err := net.SplitHostPort(c.Listen)
	if ip := net.ParseIP(host); err == nil && ip != nil && !ip.IsUnspecified() && !ip.IsLoopback() {
		return "http://" + net.JoinHostPort(host, port)
	}
	return ""
}

// Clone 深拷贝配置。
func (c *Config) Clone() *Config {
	b, _ := json.Marshal(c)
	out := &Config{}
	_ = json.Unmarshal(b, out)
	out.AdminPasswordHash = c.AdminPasswordHash
	out.AI.APIKey = c.AI.APIKey
	out.AI.APIKeyReadFailed = c.AI.APIKeyReadFailed
	out.newsConfigured = c.newsConfigured
	return out
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := yaml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(b, &raw); err == nil {
		_, c.newsConfigured = raw["news"]
		if _, ok := raw["ai"]; !ok {
			c.AI = DefaultAI()
		}
	}
	if err := c.Normalize(); err != nil {
		return nil, err
	}
	return c, nil
}

// BackfillStartTime 返回解析后的回填起始日期。
func (c *Config) BackfillStartTime() time.Time {
	t, _ := time.Parse("2006-01-02", c.BackfillStart)
	return t
}

// Realtime 是 A 股盘中行情引擎（V9b）的频率、上限与源顺序。零值用默认值：焦点个股 1.5 秒、
// 自选与指数 3 秒（每批 ≤80 只）、逐笔 3 秒、分时校准 60 秒、焦点上限 4 只、通达信主腾讯备。
// 越界值由引擎夹到上下限（焦点 1–10 秒、列表 2–30 秒、逐笔 2–30 秒、校准 30–300 秒、焦点 1–8 只）。
type Realtime struct {
	Disabled     bool     `yaml:"disabled" json:"disabled"` // true：回到旧的腾讯 3 秒批量轮询（不合成分时与 K，不拉逐笔）
	FocusMs      int      `yaml:"focus_ms" json:"focusMs"`
	ListMs       int      `yaml:"list_ms" json:"listMs"`
	TickMs       int      `yaml:"tick_ms" json:"tickMs"`
	CalibrateSec int      `yaml:"calibrate_sec" json:"calibrateSec"`
	MaxFocus     int      `yaml:"max_focus" json:"maxFocus"`
	Sources      []string `yaml:"sources" json:"sources"`    // 偏好顺序，可选 tdx、tencent；空为 tdx、tencent
	TDXHosts     []string `yaml:"tdx_hosts" json:"tdxHosts"` // 通达信行情主站（IP:端口）；空为内置列表
}

// RealtimeSources 返回去重、只含已知源的偏好顺序；为空时返回默认顺序。
func (r Realtime) RealtimeSources() []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range r.Sources {
		s = strings.ToLower(strings.TrimSpace(s))
		if (s == "tdx" || s == "tencent") && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"tdx", "tencent"}
	}
	return out
}
