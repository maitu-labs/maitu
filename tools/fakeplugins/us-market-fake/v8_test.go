package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func ask(t *testing.T, st *settings, method string, params any) (map[string]any, *rpcErr) {
	t.Helper()
	raw, _ := json.Marshal(params)
	res, rerr := handle(rpcReq{Method: method, Params: raw}, st)
	if rerr != nil {
		return nil, rerr
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out, nil
}

func initWith(t *testing.T, cfg map[string]any) (*settings, []string) {
	t.Helper()
	st := parseSettings(nil)
	res, rerr := ask(t, &st, "initialize", map[string]any{"config": cfg})
	if rerr != nil {
		t.Fatal(rerr)
	}
	var caps []string
	for _, c := range res["capabilities"].([]any) {
		caps = append(caps, c.(string))
	}
	return &st, caps
}

// 清单与 initialize 报的能力一致；批量方法里每个代码恰好落在一处；财报币种、资讯、单季期数符合 v8.go 开头的清单。
func TestV8Capabilities(t *testing.T) {
	st, caps := initWith(t, nil)
	raw, err := os.ReadFile("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version      string
		Capabilities []string
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || !slices.Equal(manifest.Capabilities, caps) {
		t.Fatalf("清单 %v 与 initialize %v 不一致（%v）", manifest.Capabilities, caps, err)
	}
	if reg, _ := os.ReadFile("../registry.json"); !strings.Contains(string(reg), `"version": "`+manifest.Version+`"`) {
		t.Fatalf("registry.json 的版本应和清单一致：%s", manifest.Version)
	}
	syms := []string{"AAPL", "NVDA", "TSLA", "MSFT", "BABA", "TSM", "MULN", "QQQ", "SPX", "ZZZZ"}
	for _, m := range []string{"events.upcoming", "estimates.snapshot"} {
		res, rerr := ask(t, st, m, map[string]any{"symbols": syms})
		if rerr != nil {
			t.Fatal(rerr)
		}
		var seen []string
		for _, it := range res["items"].([]any) {
			seen = append(seen, it.(map[string]any)["symbol"].(string))
		}
		for _, s := range res["none"].([]any) {
			seen = append(seen, s.(string))
		}
		want := slices.Clone(syms)
		slices.Sort(seen)
		slices.Sort(want)
		if !slices.Equal(seen, want) {
			t.Fatalf("%s：每个代码应恰好出现一次：%v", m, seen)
		}
	}
	for sym, want := range map[string]struct {
		cur      string
		quarters int
		news     int
	}{"AAPL": {"USD", 8, 3}, "BABA": {"CNY", 8, 3}, "TSM": {"TWD", 8, 3}, "MULN": {"", 0, 0}, "QQQ": {"", 0, 0}} {
		fin, _ := ask(t, st, "financials.quarterly", map[string]any{"symbol": sym, "limit": 12})
		rows := fin["items"].([]any)
		if len(rows) != want.quarters || (len(rows) > 0 && rows[0].(map[string]any)["currency"] != want.cur) {
			t.Errorf("%s 季度财务：%d 期 %v", sym, len(rows), rows)
		}
		if n, _ := ask(t, st, "news.list", map[string]any{"symbol": sym}); len(n["items"].([]any)) != want.news {
			t.Errorf("%s 资讯：%v", sym, n)
		}
	}
	if fin, _ := ask(t, st, "financials.quarterly", map[string]any{"symbol": "AAPL"}); fin["items"].([]any)[0].(map[string]any)["revenue"] != 114_477_000_000.0 {
		t.Error("AAPL 最近一季营收应为 1,144.77 亿美元")
	}
}

// 两个开关：按 0.1.1 运行时不报、也不答四个新方法；down 只让指定的新方法回 -32003，报价不受影响。
func TestV8Switches(t *testing.T) {
	st, caps := initWith(t, map[string]any{"legacy": "1"})
	if !slices.Equal(caps, baseCaps) {
		t.Fatalf("按 0.1.1 运行时的能力：%v", caps)
	}
	if _, rerr := ask(t, st, "events.upcoming", map[string]any{"symbols": []string{"AAPL"}}); rerr == nil || rerr.Code != -32601 {
		t.Fatalf("0.1.1 不支持这个方法：%v", rerr)
	}
	st, _ = initWith(t, map[string]any{"down": "events.upcoming, news.list"})
	for m, down := range map[string]bool{"events.upcoming": true, "news.list": true, "estimates.snapshot": false, "quotes.snapshot": false} {
		_, rerr := ask(t, st, m, map[string]any{"symbols": []string{"AAPL"}, "symbol": "AAPL"})
		if (rerr != nil && rerr.Code == -32003) != down {
			t.Errorf("%s 应回 -32003 = %v：%v", m, down, rerr)
		}
	}
	st, _ = initWith(t, map[string]any{"down": "all"})
	if _, rerr := ask(t, st, "quotes.snapshot", map[string]any{"symbols": []string{"AAPL"}}); rerr != nil {
		t.Fatalf("all 也不影响报价：%v", rerr)
	}
}
