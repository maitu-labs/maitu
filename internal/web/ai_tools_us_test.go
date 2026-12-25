package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

type sparseUS struct{ webFakeUS }

func (sparseUS) Quotes(_ context.Context, _ string, symbols []string) (ds.QuoteSnapshot, error) {
	var snap ds.QuoteSnapshot
	for _, sym := range symbols {
		if sym == "PDD" {
			snap.Items = append(snap.Items, ds.Quote{Symbol: sym, Price: 103, Session: "regular", Delayed: true, TS: time.Date(2026, 12, 17, 20, 59, 0, 0, time.UTC).UnixMilli()})
		}
	}
	return snap, nil
}

func TestAIUSSplitAndQuoteQuality(t *testing.T) {
	s, st := newToolServer(t)
	f := sparseUS{}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	ctx := t.Context()
	now := s.now()
	day := now.Format(time.DateOnly)
	bars := []store.IntlBar{{Date: now.AddDate(0, 0, -1).Format(time.DateOnly), Close: 100}, {Date: day, Close: 51}}
	if n, err := st.UpsertIntlBars(ctx, "US", "BABA", "test", bars); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	// 后一场的拆股不影响所查日期。
	if n, err := st.UpsertIntlActions(ctx, "US", "BABA", "test", []store.IntlAction{{ExDate: day, SplitRatio: 2}, {ExDate: now.AddDate(0, 0, 1).Format(time.DateOnly), SplitRatio: 3}}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if item, ok := s.usOvernightItem(ctx, "BABA", day, nil); !ok || !usNear(item.Pct, 2) || item.PrevClose != 50 {
		t.Errorf("overnight split: %+v", item)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if item, err := s.usCloseChange(cancelled, "BABA", bars); err == nil || item.Close != 51 || item.PrevClose != 0 {
		t.Fatal("missing actions should disable change")
	}
	reg := s.AIToolRegistry()
	ov, err := reg.Call(ctx, "get_us_market_overview", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Groups []struct {
			Items  []map[string]any
			UpDown map[string]int
		}
	}
	if err = json.Unmarshal([]byte(ov), &result); err != nil || len(result.Groups) != 1 || len(result.Groups[0].Items) != 2 {
		t.Fatal(ov, err)
	}
	g := result.Groups[0]
	if g.Items[0]["changePct"] != 2.0 || g.UpDown["up"] != 1 || g.UpDown["down"] != 0 {
		t.Errorf("split breadth: %s", ov)
	}
	check := func(v map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if v["changePct"] != nil || v["change"] != nil || v["time"] == nil || v["delayed"] != true || strings.Contains(string(raw), "实时") || !strings.Contains(string(raw), "昨收") {
			t.Errorf("bad quote: %s", raw)
		}
	}
	check(g.Items[1])
	out, err := reg.Call(ctx, "get_us_security", json.RawMessage(`{"code":"PDD"}`))
	if err != nil {
		t.Fatal(err)
	}
	check(usDecode(t, out)["quote"].(map[string]any))
	facts, ok := s.aiUSFacts(ctx, "PDD")
	if !ok || strings.Contains(facts, "实时") || strings.Contains(facts, "0.00%") || !strings.Contains(facts, "昨收") || !strings.Contains(facts, "延迟") || !strings.Contains(facts, "04:59") {
		t.Errorf("page facts: %s", facts)
	}
}

func TestAIUSMovingAverageBasis(t *testing.T) {
	s, _ := newToolServer(t)
	for _, info := range s.AIToolRegistry().Infos() {
		if info.Name == "get_us_security" && (!strings.Contains(info.Description, "最近日线收盘价") || strings.Contains(info.Description, "与现价的距离")) {
			t.Error("wrong basis in description")
		}
	}
	bars := make([]store.IntlBar, 20)
	for i := range bars {
		bars[i].Close = 100
	}
	bars[0].Close = 101
	bars[19] = store.IntlBar{Date: "2026-12-17", Close: 99}
	out := usDailySummary(bars)
	ma := out["movingAverages"].(map[string]any)
	if ma["baseDate"] != bars[19].Date || ma["baseClose"] != 99.0 || ma["ma20"].(map[string]float64)["distPct"] != -1 {
		t.Errorf("basis: %+v", ma)
	}
}

func TestCryptoPageFactsCollectionOff(t *testing.T) {
	s, st := newToolServer(t)
	cfg := config.Default()
	cfg.Crypto.Collect = config.CollectOff
	s.opt.Modules = job.NewModuleGate(st, func() *config.Config { return cfg })
	if got := s.aiPageFacts(t.Context(), aiChatContext{Symbol: "BTCUSDT"}); !strings.Contains(got, "采集已关闭") {
		t.Fatal(got)
	}
}
