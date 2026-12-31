package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"

	"market-thermometer/internal/job"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// V8“值得关注”：不在自选和持仓里的股票，来源是选股预设每个交易日收盘后的前 N 名（V6 signal_log 的 screener 信号），
// 按方案的历史战绩排序：回测年化超额（对沪深300）高的方案在前。样本不足（回测没算出来）或跑输基准的方案不推荐，
// 上线跟踪样本充足且平均跑输的方案也不推荐。和上一交易日相比新进入前 N 名的股票标“新入选”。

const watchworthyMax = 8

type watchTrack struct {
	ExcessCAGR    float64  `json:"excessCAGR"`
	CAGR          float64  `json:"cagr"`
	MaxDD         float64  `json:"maxDD"`
	From          string   `json:"from"`
	To            string   `json:"to"`
	Rebalances    int      `json:"rebalances"`
	Updating      bool     `json:"updating,omitempty"`
	LiveAvailable bool     `json:"liveAvailable"`
	LiveNote      string   `json:"liveNote,omitempty"`
	LiveN         int      `json:"liveN"`
	LiveExcess    *float64 `json:"liveExcess"`
}

type watchItem struct {
	Code        string     `json:"code"`
	Name        string     `json:"name"`
	Price       *float64   `json:"price"`
	Pct         *float64   `json:"pct"`
	Preset      string     `json:"preset"`
	PresetLabel string     `json:"presetLabel"`
	NewEntry    bool       `json:"newEntry"`
	Rank        int        `json:"rank"` // 在方案前 N 名里的名次（从 1 起）
	TradeDate   string     `json:"tradeDate"`
	Track       watchTrack `json:"track"`
}

type watchSkip struct {
	Preset string `json:"preset"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type watchPreset struct {
	preset   screen.Preset
	track    watchTrack
	date     string
	codes    []string
	newCodes map[string]bool
	hasPrev  bool
}

// rankWatchworthy 是值得关注的纯函数：方案按回测年化超额从高到低，方案内按名次；同一只股票只保留战绩最好的方案；排除自选与持仓。
func rankWatchworthy(presets []watchPreset, mine map[string]bool, limit int) []watchItem {
	sort.SliceStable(presets, func(i, j int) bool { return presets[i].track.ExcessCAGR > presets[j].track.ExcessCAGR })
	seen := map[string]bool{}
	var out []watchItem
	// 先放各方案的新入选（今天才出现的候选更值得看一眼），再按名次补齐。
	for pass := 0; pass < 2; pass++ {
		for _, p := range presets {
			for i, code := range p.codes {
				if mine[code] || seen[code] {
					continue
				}
				isNew := p.newCodes[code]
				if pass == 0 && !isNew {
					continue
				}
				seen[code] = true
				out = append(out, watchItem{Code: code, Preset: p.preset.ID, PresetLabel: p.preset.Label, NewEntry: isNew, Rank: i + 1, TradeDate: p.date, Track: p.track})
				if len(out) >= limit {
					return out
				}
			}
		}
	}
	return out
}

// screenerCodes 解析 screener 信号的 payload.codes。
func screenerCodes(raw json.RawMessage) []string {
	var p struct {
		Codes []string `json:"codes"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return p.Codes
}

func (s *Server) watchPresets(ctx context.Context) ([]watchPreset, []watchSkip, bool) {
	var ready []watchPreset
	var skipped []watchSkip
	var anyUpdating bool
	for _, p := range screen.Presets {
		if p.Factor == "" {
			continue // ETF 方案没有截面回测，不进“值得关注”
		}
		cached, err := job.CachedPresetBacktest(ctx, s.store, p.ID)
		if err != nil {
			cached = nil
		}
		cached, updating := cached.ForDisplay()
		anyUpdating = anyUpdating || updating // 上次跑输而被排除的方案，更新后也可能入选
		if ok, reason := cached.Usable(); !ok {
			skipped = append(skipped, watchSkip{Preset: p.ID, Label: p.Label, Reason: "样本不足：" + reason})
			continue
		}
		if cached.ExcessCAGR < 0 {
			reason := fmt.Sprintf("回测年化跑输沪深300 %.1f 个百分点", -cached.ExcessCAGR*100)
			if updating {
				reason = "回测正在更新"
			}
			skipped = append(skipped, watchSkip{Preset: p.ID, Label: p.Label, Reason: reason})
			continue
		}
		tr := watchTrack{ExcessCAGR: cached.ExcessCAGR, CAGR: cached.CAGR, MaxDD: cached.MaxDD, From: cached.From, To: cached.To, Rebalances: cached.Rebalances, Updating: updating}
		if stats, err := s.store.SignalStats(ctx, store.SignalScreener, p.ID, "", 20); err == nil {
			// 展示与信号表一致，待重算或缺基准时不报超额。淘汰仍按原有效样本判断。
			live, _ := job.LiveFromStats(stats, 20)
			tr.LiveAvailable = true
			tr.LiveN, tr.LiveNote, tr.LiveExcess = live.N, live.Note, live.AvgExcess
			if stats.N >= job.TrackMinSamples && stats.AvgExcess != nil && *stats.AvgExcess < 0 {
				skipped = append(skipped, watchSkip{Preset: p.ID, Label: p.Label, Reason: "上线以来入选股 20 日平均跑输沪深300"})
				continue
			}
		}
		recs, err := s.store.RecentSignals(ctx, store.SignalScreener, p.ID, 2)
		if err != nil || len(recs) == 0 {
			skipped = append(skipped, watchSkip{Preset: p.ID, Label: p.Label, Reason: "还没有收盘后的入选记录（全市场日线到齐后每天记一次）"})
			continue
		}
		wp := watchPreset{preset: p, track: tr, date: recs[0].TradeDate, codes: screenerCodes(recs[0].Payload), newCodes: map[string]bool{}}
		if len(recs) > 1 && recs[1].TradeDate != recs[0].TradeDate {
			wp.hasPrev = true
			prev := map[string]bool{}
			for _, c := range screenerCodes(recs[1].Payload) {
				prev[c] = true
			}
			for _, c := range wp.codes {
				if !prev[c] {
					wp.newCodes[c] = true
				}
			}
		}
		ready = append(ready, wp)
	}
	return ready, skipped, anyUpdating
}

// homeWatchworthy GET /api/home/watchworthy
func (s *Server) homeWatchworthy(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	ctx := r.Context()
	presets, skipped, updating := s.watchPresets(ctx)
	payload := map[string]any{"items": []watchItem{}, "skipped": skipped, "minSamples": job.TrackMinSamples, "updating": updating}
	if len(presets) == 0 {
		payload["sufficient"] = false
		payload["reason"] = "选股方案的历史战绩还没算出来，或都跑输基准，暂不推荐（样本不足的不推荐）"
		if updating {
			payload["reason"] = "选股方案回测正在更新，暂时没有候选"
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	items := rankWatchworthy(presets, s.mineStockCodes(ctx), watchworthyMax)
	secs := make([]store.Security, 0, len(items))
	for _, it := range items {
		secs = append(secs, store.Security{Kind: store.SecStock, Code: it.Code})
	}
	names := s.secNames(ctx, secs)
	snap := s.home.market.Status().Snapshot
	for i := range items {
		items[i].Name = names[store.SecStock+":"+items[i].Code]
		if snap != nil {
			if hs, ok := snap.Stocks[items[i].Code]; ok && hs.Price > 0 {
				items[i].Price = floatPtr(hs.Price)
				if pct, ok := hs.Pct(); ok {
					items[i].Pct = floatPtr(pct)
				}
			}
		}
	}
	payload["sufficient"] = len(items) > 0
	if len(items) == 0 {
		payload["reason"] = "跑赢基准的方案今天选出的股票都已经在你的自选或持仓里"
	}
	payload["items"] = items
	writeJSON(w, http.StatusOK, payload)
}
