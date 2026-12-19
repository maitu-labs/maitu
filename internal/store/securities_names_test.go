package store

import (
	"fmt"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestSecurityNamesBatchAndCache(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	if err := s.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "510300": "沪深300ETF", "920000": "安徽凤凰", "000002": "  "}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFundInfo(ctx, []ds.FundInfo{{Code: "000001", Name: "华夏成长混合"}}, now); err != nil {
		t.Fatal(err)
	}
	items := []Security{
		{Kind: SecStock, Code: "600519"}, {Kind: SecFund, Code: "510300"}, {Kind: SecStock, Code: "920000"},
		{Kind: SecOFund, Code: "000001"}, {Kind: SecStock, Code: "000001"}, {Kind: SecStock, Code: "000002"},
		{Kind: SecStock, Code: "600519"},
	}
	got, err := s.SecurityNames(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"stock:600519": "贵州茅台", "fund:510300": "沪深300ETF", "stock:920000": "安徽凤凰", "ofund:000001": "华夏成长混合"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
	// 命中缓存后改名：SaveNames 使缓存失效，下一次立即读到新名称
	if err := s.SaveNames(ctx, map[string]string{"600519": "ST茅台", "000001": "平安银行"}, now); err != nil {
		t.Fatal(err)
	}
	got, err = s.SecurityNames(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	if got["stock:600519"] != "ST茅台" || got["stock:000001"] != "平安银行" || got["ofund:000001"] != "华夏成长混合" {
		t.Fatalf("after rename = %v", got)
	}
}

func TestSecurityNamesManyCodes(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	names := map[string]string{}
	var items []Security
	for i := range 1203 {
		code := fmt.Sprintf("6%05d", i)
		names[code] = "名称" + code
		items = append(items, Security{Kind: SecStock, Code: code})
	}
	if err := s.SaveNames(ctx, names, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.SecurityNames(ctx, items)
	if err != nil || len(got) != len(items) {
		t.Fatalf("len = %d, err = %v", len(got), err)
	}
}

func TestNameCacheDropsStalePut(t *testing.T) {
	var c nameCache
	now := time.Now()
	gen := c.generation()
	c.invalidate() // 查询期间名称被刷新
	c.put(gen, map[string]string{"stock:600519": "旧名"}, now)
	if _, ok := c.get("stock:600519", now); ok {
		t.Fatal("stale put should be dropped")
	}
	c.put(c.generation(), map[string]string{"stock:600519": "新名"}, now)
	if n, ok := c.get("stock:600519", now); !ok || n != "新名" {
		t.Fatalf("get = %q %v", n, ok)
	}
	if _, ok := c.get("stock:600519", now.Add(nameCacheTTL+time.Second)); ok {
		t.Fatal("expired entry should miss")
	}
}

func TestMissingNameCodes(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Now()
	if err := s.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "600000", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.WatchStock(ctx, SecStock, "920000", now); err != nil {
		t.Fatal(err)
	}
	if err := s.WatchStock(ctx, SecOFund, "000001", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNames(ctx, map[string]string{"600519": "贵州茅台"}, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.MissingNameCodes(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[600000 920000]" {
		t.Fatalf("missing = %v", got)
	}
}

// v4 P18（复评 P2-9）：除息日等交易所给简称临时加前缀并截掉末尾（“中国银行”→“XD中国银”）。名称照存交易所写法，
// plain_name 记住加前缀之前的简称；第二天恢复原简称时清空；对不上的（改过名）不记。
func TestSaveNamesRemembersPlainNameAcrossExchangePrefix(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	if err := s.SaveNames(ctx, map[string]string{"601988": "中国银行", "601328": "交通银行", "301661": "猎奇股份", "000100": "TCL科技", "600001": "老名字"}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNames(ctx, map[string]string{"601988": "XD中国银", "601328": "XD交通银", "301661": "C猎奇", "000100": "TCL科技", "600001": "XD新名字", "688999": "N新股"}, now); err != nil {
		t.Fatal(err)
	}
	// v5 终审 P2-6：记得原简称时名称存“前缀 + 原简称”，不再是被截断的“XD中国银”；对不上的照存交易所写法。
	got, err := s.SecurityNames(ctx, []Security{{Kind: SecStock, Code: "601988"}, {Kind: SecStock, Code: "301661"}, {Kind: SecStock, Code: "600001"}, {Kind: SecStock, Code: "688999"}})
	if err != nil || got["stock:601988"] != "XD中国银行" || got["stock:301661"] != "C猎奇股份" || got["stock:600001"] != "XD新名字" || got["stock:688999"] != "N新股" {
		t.Fatalf("prefixed names: %v %v", got, err)
	}
	plain, err := s.PlainNames(ctx, []string{"601988", "601328", "301661", "000100", "600001", "688999"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"601988": "中国银行", "601328": "交通银行", "301661": "猎奇股份"}
	if fmt.Sprint(plain) != fmt.Sprint(want) {
		t.Fatalf("plain names = %v, want %v", plain, want)
	}
	// 同一天再存一次带前缀的名称：仍记得原简称
	if err := s.SaveNames(ctx, map[string]string{"601988": "XD中国银"}, now); err != nil {
		t.Fatal(err)
	}
	if plain, _ = s.PlainNames(ctx, []string{"601988"}); plain["601988"] != "中国银行" {
		t.Fatalf("plain name lost on resave: %v", plain)
	}
	if got, _ = s.SecurityNames(ctx, []Security{{Kind: SecStock, Code: "601988"}}); got["stock:601988"] != "XD中国银行" {
		t.Fatalf("full name lost on resave: %v", got)
	}
	// 次日恢复原简称：plain_name 清空
	if err := s.SaveNames(ctx, map[string]string{"601988": "中国银行"}, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if plain, _ = s.PlainNames(ctx, []string{"601988"}); len(plain) != 0 {
		t.Fatalf("plain name not cleared: %v", plain)
	}
	if got, _ = s.SecurityNames(ctx, []Security{{Kind: SecStock, Code: "601988"}}); got["stock:601988"] != "中国银行" {
		t.Fatalf("name not restored: %v", got)
	}
	for name, want := range map[string][2]string{"XD中国银": {"XD", "中国银"}, "C猎奇": {"C", "猎奇"}, "TCL科技": {"", "TCL科技"}, "ST海王": {"", "ST海王"}, "N新股": {"N", "新股"}} {
		if p, b := SplitExchangeNamePrefix(name); p != want[0] || b != want[1] {
			t.Errorf("SplitExchangeNamePrefix(%q) = %q, %q", name, p, b)
		}
	}
}

// v5 终审 P2-6 后续：全新空库或新股 N/C 期间库里没有原简称，补全称任务从东财 F10 换来“XD贵州茅台”存进库后，
// 同一天行情或清单再给截断的“XD贵州茅”不能把它冲掉；次日恢复原简称时照常改回。
func TestSaveNamesKeepsFullPrefixedName(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	if err := s.SaveNames(ctx, map[string]string{"600519": "XD贵州茅台", "301661": "N猎奇股份"}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNames(ctx, map[string]string{"600519": "XD贵州茅", "301661": "C猎奇"}, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.SecurityNames(ctx, []Security{{Kind: SecStock, Code: "600519"}, {Kind: SecStock, Code: "301661"}})
	if err != nil || got["stock:600519"] != "XD贵州茅台" || got["stock:301661"] != "C猎奇" {
		t.Fatalf("names = %v %v", got, err)
	}
	if plain, _ := s.PlainNames(ctx, []string{"600519", "301661"}); plain["600519"] != "贵州茅台" || plain["301661"] != "" {
		t.Fatalf("plain = %v", plain)
	}
	if err := s.SaveNames(ctx, map[string]string{"600519": "贵州茅台"}, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.SecurityNames(ctx, []Security{{Kind: SecStock, Code: "600519"}}); got["stock:600519"] != "贵州茅台" {
		t.Fatalf("restored = %v", got)
	}
}
