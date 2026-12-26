package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPreservesExplicitNewsDisabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("news:\n  enabled: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.News.Enabled {
		t.Fatalf("explicit news.enabled=false was overwritten: %+v", c.News)
	}
}

func TestClonePreservesNewsConfigurationMarker(t *testing.T) {
	c := Default()
	c.News.Enabled = false
	c.News.Sources = nil
	c.MarkNewsConfigured()
	clone := c.Clone()
	if err := clone.Normalize(); err != nil {
		t.Fatal(err)
	}
	if clone.News.Enabled || clone.News.Sources != nil {
		t.Fatalf("clone changed explicit disabled news config: %+v", clone.News)
	}
}

func TestNormalizeDefaultsNewsWhenLegacyConfigHasNoNewsKey(t *testing.T) {
	c := &Config{}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if !c.News.Enabled || len(c.News.Sources) == 0 {
		t.Fatalf("legacy config did not receive news defaults: %+v", c.News)
	}
}

func TestNormalizeNewsPushDefaultsKeepDisabled(t *testing.T) {
	c := &Config{}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.News.Push.Enabled {
		t.Fatal("旧配置缺 news.push 键时不得开启推送")
	}
	if c.News.Push.MinImportance != 3 || c.News.Push.WatchedMinImportance != 2 {
		t.Fatalf("news.push 阈值默认值错误：%+v", c.News.Push)
	}
}

func TestNormalizeNewsPushOldAppConfigStaysDisabled(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"listen":"127.0.0.1:8080","news":{"enabled":false,"sources":[]}}`), &c); err != nil {
		t.Fatal(err)
	}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.News.Push.Enabled || c.News.Push.MinImportance != 3 || c.News.Push.WatchedMinImportance != 2 {
		t.Fatalf("旧 app_config 的 news.push 应按默认值处理且保持关闭：%+v", c.News.Push)
	}
}

func TestNormalizeNewsPushClampsThresholds(t *testing.T) {
	c := Default()
	c.News.Push.MinImportance = 9
	c.News.Push.WatchedMinImportance = -1
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.News.Push.MinImportance != 3 || c.News.Push.WatchedMinImportance != 2 {
		t.Fatalf("阈值越界应回到默认值：%+v", c.News.Push)
	}
}

func TestNormalizeNewsPushRejectsBadQuiet(t *testing.T) {
	c := Default()
	c.News.Push.QuietStart = "25:00"
	if err := c.Normalize(); err == nil {
		t.Fatal("非法静默时间应报错")
	}
	c.News.Push.QuietStart = "23:00"
	c.News.Push.QuietEnd = "07:30"
	if err := c.Normalize(); err != nil {
		t.Fatalf("合法跨午夜静默时段不应报错：%v", err)
	}
}

// N8：news.llmTags 默认关闭，Normalize 不开启，YAML 显式 true 可解析。
func TestNewsLLMTagsDefaultsOffAndParsesYaml(t *testing.T) {
	c := Default()
	if c.News.LLMTags {
		t.Fatal("llmTags 默认应为关闭")
	}
	if err := c.Normalize(); err != nil || c.News.LLMTags {
		t.Fatalf("Normalize 不应开启 llmTags：%v %+v", err, c.News)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("news:\n  llmTags: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path)
	if err != nil || !c2.News.LLMTags {
		t.Fatalf("yaml llmTags 未解析：%+v %v", c2.News, err)
	}
}

// X2：旧配置缺 crypto.perp 键时按关闭处理，不填默认值、不发请求。
func TestNormalizePerpMissingKeyStaysDisabled(t *testing.T) {
	c := &Config{}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.Crypto.Perp.Enabled || len(c.Crypto.Perp.Venues) != 0 || c.Crypto.Perp.FundingDays != 0 {
		t.Fatalf("缺键不应启用或填默认：%+v", c.Crypto.Perp)
	}
	if err := Default().Normalize(); err != nil {
		t.Fatal(err)
	}
	if Default().Crypto.Perp.Enabled {
		t.Fatal("默认配置 perp 应关闭")
	}
}

// X2：enabled=true 时补齐默认 venues/symbols/history/fundingDays/oiPeriod/oiDays。
func TestNormalizePerpEnabledFillsDefaults(t *testing.T) {
	c := Default()
	c.Crypto.Perp = CryptoPerp{Enabled: true}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	p := c.Crypto.Perp
	if len(p.Venues) != 1 || p.Venues[0] != "okx" || len(p.Symbols) != 3 || p.Symbols[0] != "BTCUSDT" {
		t.Fatalf("venues/symbols 默认值：%+v", p)
	}
	if p.History["1h"] != 180 || p.History["1d"] != 1000 || p.FundingDays != 180 || p.OIPeriod != "1H" || p.OIDays != 30 {
		t.Fatalf("history/funding/oi 默认值：%+v", p)
	}
}

// X2：oiPeriod 归一化与 rubik 窗口上限校验；非法 venue 拒绝。
func TestNormalizePerpValidates(t *testing.T) {
	c := Default()
	c.Crypto.Perp = CryptoPerp{Enabled: true, OIPeriod: "1h", OIDays: 30}
	if err := c.Normalize(); err != nil || c.Crypto.Perp.OIPeriod != "1H" {
		t.Fatalf("1h 应归一化为 1H：%v %+v", err, c.Crypto.Perp)
	}
	c = Default()
	c.Crypto.Perp = CryptoPerp{Enabled: true, OIPeriod: "1H", OIDays: 31}
	if err := c.Normalize(); err == nil {
		t.Fatal("1H 粒度 oiDays>30 应报错")
	}
	c = Default()
	c.Crypto.Perp = CryptoPerp{Enabled: true, OIPeriod: "2h"}
	if err := c.Normalize(); err == nil {
		t.Fatal("非法 oiPeriod 应报错")
	}
	c = Default()
	c.Crypto.Perp = CryptoPerp{Enabled: true, Venues: []string{"bybit"}}
	if err := c.Normalize(); err == nil {
		t.Fatal("非法 venue 应报错")
	}
}

// X2：YAML 小窗口 perp 配置可解析（副本验证用）。
func TestLoadPerpYaml(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "crypto:\n  perp:\n    enabled: true\n    venues: [okx, binance]\n    symbols: [BTCUSDT]\n    history:\n      1h: 7\n    funding_days: 7\n    oi_days: 7\n"
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Crypto.Perp
	if !p.Enabled || len(p.Venues) != 2 || len(p.Symbols) != 1 || p.History["1h"] != 7 || p.FundingDays != 7 || p.OIDays != 7 || p.OIPeriod != "1H" {
		t.Fatalf("yaml perp 解析：%+v", p)
	}
}

// X3：crypto.primary 默认 auto，仅允许 auto/okx/binance；旧配置缺键按 auto。
func TestCryptoPrimaryNormalize(t *testing.T) {
	c := Default()
	if err := c.Normalize(); err != nil || c.Crypto.Primary != "auto" {
		t.Fatalf("默认 primary=%q err=%v", c.Crypto.Primary, err)
	}
	for in, want := range map[string]string{"okx": "okx", "binance": "binance", "OKX": "okx", " auto ": "auto", "": "auto"} {
		c := Default()
		c.Crypto.Primary = in
		if err := c.Normalize(); err != nil || c.Crypto.Primary != want {
			t.Fatalf("%q → %q err=%v, want %q", in, c.Crypto.Primary, err, want)
		}
	}
	c = Default()
	c.Crypto.Primary = "bybit"
	if err := c.Normalize(); err == nil {
		t.Fatal("非法 primary 应报错")
	}
}

// 旧 config.yaml 里已经从示例删掉的配置项、以及程序从不认识的项，都不能让导入失败。
func TestLoadToleratesRemovedAndUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	old := `listen: 127.0.0.1:9090
retired_top_level: 1
sources:
  enabled: [eastmoney]
  options: {eastmoney: {interval_ms: 300}}
stocks:
  source: tencent
crypto:
  options: {okx: {base: "https://example.com"}}
ai:
  provider: deepseek
  retired_field: true
`
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("旧配置文件应能照常读入：%v", err)
	}
	if c.Listen != "127.0.0.1:9090" || len(c.Stocks.SourceList()) != 1 || c.Stocks.SourceList()[0] != "tencent" {
		t.Fatalf("旧配置里仍有效的项没有读到：listen=%q stocks=%v", c.Listen, c.Stocks.SourceList())
	}
}

func TestNewsCoinDeskOptIn(t *testing.T) {
	c := Default()
	for _, name := range c.News.Sources {
		if name == "coindesk_rss" {
			t.Fatal("CoinDesk requires a challenge")
		}
	}
	c.News.Sources = []string{"coindesk_rss"}
	if err := c.Normalize(); err != nil || len(c.News.Sources) != 1 || c.News.Sources[0] != "coindesk_rss" {
		t.Fatalf("explicit choice lost: %v, %v", c.News.Sources, err)
	}
}
