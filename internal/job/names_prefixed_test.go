package job

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"market-thermometer/internal/store"
)

// v5 终审 P2-6 后续：交易所临时前缀把简称末尾截掉（“XD贵州茅”）时，库里记得原简称的交给 SaveNames 补全，
// 记不得的（全新空库、新股 N/C 期间）向东财 F10 查完整简称；查不到、对不上或失败时保留原名，对不上的一段时间内不重复查。
func TestExpandPrefixedNames(t *testing.T) {
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	r, st, _ := newFastSyncRunner(t, now, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	ctx := t.Context()
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台"}, now); err != nil {
		t.Fatal(err)
	}
	var asked [][]string
	fail := false
	r.shortNames = func(_ context.Context, codes []string) (map[string]string, error) {
		asked = append(asked, slices.Clone(codes))
		if fail {
			return nil, errors.New("东财接口疑似限流")
		}
		return map[string]string{"600132": "重庆啤酒", "301661": "猎奇股份", "688999": "完全不同"}, nil
	}
	names := map[string]string{
		"600519": "XD贵州茅", // 库里有原简称：不查
		"600132": "XD重庆啤", // 全新：查到完整简称
		"301661": "N猎奇",   // 新股首日：查到完整简称
		"688999": "C新名字",  // 查到的不是它的延长：保留
		"000100": "TCL科技", // 不是临时前缀：不查
	}
	if n := r.expandPrefixedNames(ctx, names); n != 2 {
		t.Fatalf("expanded = %d, names = %v", n, names)
	}
	if len(asked) != 1 || !slices.Equal(asked[0], []string{"301661", "600132", "688999"}) {
		t.Fatalf("asked = %v", asked)
	}
	if names["600132"] != "XD重庆啤酒" || names["301661"] != "N猎奇股份" || names["688999"] != "C新名字" || names["600519"] != "XD贵州茅" || names["000100"] != "TCL科技" {
		t.Fatalf("names = %v", names)
	}
	if err := st.SaveNames(ctx, names, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.SecurityNames(ctx, []store.Security{{Kind: store.SecStock, Code: "600519"}, {Kind: store.SecStock, Code: "600132"}, {Kind: store.SecStock, Code: "301661"}})
	if err != nil || got["stock:600519"] != "XD贵州茅台" || got["stock:600132"] != "XD重庆啤酒" || got["stock:301661"] != "N猎奇股份" {
		t.Fatalf("saved = %v %v", got, err)
	}

	// 同一天清单再刷新：库里已能补全的不再查，刚才对不上的在重试间隔内也不查。
	again := map[string]string{"600519": "XD贵州茅", "600132": "XD重庆啤", "301661": "N猎奇", "688999": "C新名字"}
	if n := r.expandPrefixedNames(ctx, again); n != 0 || len(asked) != 1 {
		t.Fatalf("second pass expanded = %d, asked = %v", n, asked)
	}
	if err := st.SaveNames(ctx, again, now); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.SecurityNames(ctx, []store.Security{{Kind: store.SecStock, Code: "600132"}}); got["stock:600132"] != "XD重庆啤酒" {
		t.Fatalf("full name overwritten by truncated one: %v", got)
	}

	// 新股从 N 变成 C：库里记下的原简称（猎奇股份）照样能补全，不用再查。
	next := map[string]string{"301661": "C猎奇"}
	if n := r.expandPrefixedNames(ctx, next); n != 0 || len(asked) != 1 {
		t.Fatalf("N→C: expanded = %d, asked = %v", n, asked)
	}
	if err := st.SaveNames(ctx, next, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.SecurityNames(ctx, []store.Security{{Kind: store.SecStock, Code: "301661"}}); got["stock:301661"] != "C猎奇股份" {
		t.Fatalf("N→C saved = %v", got)
	}

	// 接口失败时保留原名。
	fail = true
	fresh := map[string]string{"601988": "XD中国银"}
	if n := r.expandPrefixedNames(ctx, fresh); n != 0 || fresh["601988"] != "XD中国银" || len(asked) != 2 {
		t.Fatalf("failure: expanded = %d, names = %v, asked = %v", n, fresh, asked)
	}
}

func TestStoreCanComplete(t *testing.T) {
	cases := []struct {
		prefix, base, stored, plain string
		want                        bool
	}{
		{"XD", "贵州茅", "贵州茅台", "", true},
		{"XD", "贵州茅", "XD贵州茅", "贵州茅台", true},
		{"XD", "贵州茅", "XD贵州茅台", "", true},
		{"XD", "贵州茅", "XD贵州茅", "", false},
		{"C", "猎奇", "N猎奇股份", "", false},
		{"XD", "新名字", "老名字", "", false},
		{"XD", "贵州茅", "", "", false},
	}
	for _, c := range cases {
		if got := storeCanComplete(c.prefix, c.base, c.stored, c.plain); got != c.want {
			t.Errorf("storeCanComplete(%q,%q,%q,%q) = %v", c.prefix, c.base, c.stored, c.plain, got)
		}
	}
}
