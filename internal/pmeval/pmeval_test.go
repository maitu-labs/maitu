package pmeval

import (
	"errors"
	"math"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func requireEvaluation(t *testing.T, signals []Signal, cfg Config, feed *Feed) Report {
	t.Helper()
	report, err := Evaluate(signals, cfg, feed)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestReplayReturnsFeedErrors(t *testing.T) {
	readErr := errors.New("query failed")
	book := ds.Book{Bids: []ds.BookLevel{{Price: .5, Size: 100}}, Asks: []ds.BookLevel{{Price: .6, Size: 100}}}
	nextBook := func(string, int64, int64) (ds.Book, bool, error) { return book, true, nil }
	signal := Signal{ID: 1, T: 1_700_000_000_000, Cond: "condition", Token0: "token", Series: "btc-up-or-down-15m",
		EndT: 1_700_000_015, P: .7, Ask: .6, Edge: .1, Winner: 0}
	for _, test := range []struct {
		name string
		mode string
		feed Feed
	}{
		{"spot", "taker", Feed{LastSpotT: func(string, int64) (int64, bool, error) { return 0, false, readErr }}},
		{"next book", "taker", Feed{NextBook: func(string, int64, int64) (ds.Book, bool, error) { return ds.Book{}, false, readErr }}},
		{"previous book", "taker", Feed{PrevBook: func(string, int64) (ds.Book, bool, error) { return ds.Book{}, false, readErr }}},
		{"maker books", "maker", Feed{NextBook: nextBook, BooksInRange: func(string, int64, int64) ([]ds.Book, error) { return nil, readErr }}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ExecMode = test.mode
			report, err := Evaluate([]Signal{signal}, cfg, &test.feed)
			if !errors.Is(err, readErr) || report.RawSignals != 0 {
				t.Fatalf("expected query error and no partial report, got %+v, %v", report, err)
			}
		})
	}
}

func TestReplayStopsAtMarketEnd(t *testing.T) {
	base := int64(1_700_000_000_000)
	for _, mode := range []string{"maker", "taker"} {
		t.Run(mode, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ExecMode = mode
			expired := Signal{ID: 1, T: base, Cond: "expired", Token0: "expired", EndT: base/1000 + 1,
				P: .7, Ask: .55, Edge: .13, Winner: 0}
			active := expired
			active.ID, active.Cond, active.Token0, active.EndT = 2, "active", "active", base/1000+2
			endMs := active.EndT * 1000
			book := ds.Book{Bids: []ds.BookLevel{{Price: .52, Size: 100}}, Asks: []ds.BookLevel{{Price: .55, Size: 100}}}
			closingBook := ds.Book{Asks: []ds.BookLevel{{Price: .50, Size: 100}}}
			checked := make(map[string]bool)
			check := func(token string, upper int64) {
				t.Helper()
				checked[token] = true
				if token == "active" && upper != endMs-1 {
					t.Errorf("%s: book query ends at %d, want %d", mode, upper, endMs-1)
				}
			}
			feed := &Feed{
				NextBook: func(token string, from, to int64) (ds.Book, bool, error) {
					check(token, to)
					if mode == "maker" {
						return book, true, nil
					}
					return closingBook, to >= endMs, nil
				},
				BooksInRange: func(token string, from, to int64) ([]ds.Book, error) {
					check(token, to)
					if to >= endMs {
						return []ds.Book{closingBook}, nil
					}
					return nil, nil
				},
			}
			rep := requireEvaluation(t, []Signal{expired, active}, cfg, feed).Replay
			if rep.Executed != 0 || checked["expired"] || !checked["active"] {
				t.Fatalf("replay %+v, consulted books %v", rep, checked)
			}
			for _, trade := range rep.Trades {
				if trade.ID == expired.ID && trade.SkipReason == "expired" {
					return
				}
			}
			t.Fatalf("expired signal not recorded: %+v", rep.Trades)
		})
	}
}

func TestMakerCrossMustFollowPricingSnapshot(t *testing.T) {
	base := int64(1_700_000_000_000)
	signal := Signal{ID: 1, T: base, Cond: "market", Token0: "token", EndT: base/1000 + 10,
		P: .7, Ask: .55, Edge: .15, Winner: 0}
	cfg := DefaultConfig()
	cfg.ExecMode = "maker"
	pricing := ds.Book{Time: time.UnixMilli(base + 2_500), Bids: []ds.BookLevel{{Price: .52, Size: 100}}, Asks: []ds.BookLevel{{Price: .55, Size: 100}}}
	cross := ds.Book{Time: time.UnixMilli(base + 3_000), Asks: []ds.BookLevel{{Price: .5, Size: 100}}}
	var scanCount int
	feed := &Feed{
		NextBook: func(string, int64, int64) (ds.Book, bool, error) { return pricing, true, nil },
		BooksInRange: func(_ string, from, to int64) ([]ds.Book, error) {
			scanCount++
			if from != pricing.Time.UnixMilli()+1 || to != signal.EndT*1000-1 {
				t.Fatalf("maker scan range [%d, %d] does not follow %d", from, to, pricing.Time.UnixMilli())
			}
			return []ds.Book{cross}, nil
		},
	}
	if got := requireEvaluation(t, []Signal{signal}, cfg, feed).Replay; got.Executed != 1 || scanCount != 1 {
		t.Fatalf("expected one maker fill on the following snapshot, got %+v", got)
	}
	pricing.Time = time.UnixMilli(signal.EndT*1000 - 1)
	if got := requireEvaluation(t, []Signal{signal}, cfg, feed).Replay; got.Executed != 0 || scanCount != 1 {
		t.Fatalf("no snapshot can cross after the final pricing snapshot, got %+v", got)
	}
}

func TestReplaySettlementEquityIncludesOpenPositions(t *testing.T) {
	base := int64(1_700_000_000_000)
	feed := &Feed{NextBook: func(_ string, _, _ int64) (ds.Book, bool, error) {
		return ds.Book{Asks: []ds.BookLevel{{Price: .5, Size: 100}}}, true, nil
	}}
	first := Signal{ID: 1, T: base, Cond: "first", Token0: "first", EndT: base/1000 + 10,
		P: .7, Ask: .5, Edge: .2, Winner: 1}
	second := first
	second.ID, second.T, second.Cond, second.Token0, second.Winner = 2, base+2000, "second", "second", 0
	// A simultaneous loss and win change the equity by zero at the shared expiry.
	sameEnd := requireEvaluation(t, []Signal{first, second}, DefaultConfig(), feed).Replay
	if sameEnd.Executed != 2 || sameEnd.NetPnL != 0 || len(sameEnd.Curve) != 1 || sameEnd.Curve[0].Equity != 1000 || sameEnd.MaxDD != 0 {
		t.Fatalf("simultaneous settlement: %+v", sameEnd)
	}
	// The second position remains valued at cost at the first settlement.
	second.EndT += 10
	staggered := requireEvaluation(t, []Signal{first, second}, DefaultConfig(), feed).Replay
	if len(staggered.Curve) != 2 || staggered.Curve[0].Equity != 980 || staggered.Curve[1].Equity != 1000 || staggered.MaxDD != -.02 {
		t.Fatalf("staggered settlement: %+v", staggered)
	}
}

func TestReplayDailyPnLCoversAllFills(t *testing.T) {
	base := time.Date(2026, 12, 1, 23, 50, 0, 0, time.UTC)
	var sigs []Signal
	for i := range 202 {
		at := base.Add(time.Duration(i) * time.Minute)
		winner := 0
		if i < 10 {
			winner = 1
		}
		sigs = append(sigs, Signal{ID: int64(i + 1), T: at.UnixMilli(), Cond: "sample", Token0: "sample",
			EndT: at.Unix() + 30, P: .7, Ask: .5, Edge: .2, Winner: winner})
	}
	feed := &Feed{NextBook: func(_ string, at, _ int64) (ds.Book, bool, error) {
		return ds.Book{Time: time.UnixMilli(at), Asks: []ds.BookLevel{{Price: .5, Size: 100}}}, true, nil
	}}
	cfg := DefaultConfig()
	cfg.FirstPerMarket = false
	r := requireEvaluation(t, sigs, cfg, feed).Replay
	if len(r.Trades) != 200 || len(r.ByDay) != 2 {
		t.Fatalf("trade detail count %d, daily totals %+v", len(r.Trades), r.ByDay)
	}
	if got := r.ByDay[0]; got != (ReplayBucket{Key: "2026-12-01", Executed: 10, NetPnL: -200}) {
		t.Fatalf("first day %+v", got)
	}
	if got := r.ByDay[1]; got != (ReplayBucket{Key: "2026-12-02", Executed: 192, NetPnL: 3840}) {
		t.Fatalf("second day %+v", got)
	}
	if r.ByDay[0].NetPnL+r.ByDay[1].NetPnL != r.NetPnL {
		t.Fatalf("daily totals %+v, replay total %f", r.ByDay, r.NetPnL)
	}
}

func TestEvaluateAndReplay(t *testing.T) {
	baseT := int64(1700000000_000)
	sigs := []Signal{
		// 市场 1：两条信号（去重应只留第一条），exact，赢
		{ID: 1, T: baseT, Slug: "btc-updown-5m-1", Series: "btc-up-or-down-5m", Cond: "c1", Token0: "t1", Outcome: 0, EndT: baseT/1000 + 300,
			P: 0.70, Ask: 0.55, FeeRate: 0.05, Edge: 0.13, KSrc: "exact", Tau: 120, Winner: 0, MinSize: 5},
		{ID: 2, T: baseT + 30_000, Slug: "btc-updown-5m-1", Series: "btc-up-or-down-5m", Cond: "c1", Token0: "t1", Outcome: 0, EndT: baseT/1000 + 300,
			P: 0.72, Ask: 0.56, FeeRate: 0.05, Edge: 0.14, KSrc: "exact", Tau: 90, Winner: 0, MinSize: 5},
		// 市场 2：spot，输
		{ID: 3, T: baseT + 600_000, Slug: "eth-updown-5m-2", Series: "eth-up-or-down-5m", Cond: "c2", Token0: "t2", Outcome: 1, EndT: (baseT+600_000)/1000 + 300,
			P: 0.65, Ask: 0.50, FeeRate: 0.01, Edge: 0.14, KSrc: "spot", Tau: 45, Winner: 0, MinSize: 5},
		// 市场 3：心跳超时应跳过
		{ID: 4, T: baseT + 1_200_000, Slug: "btc-updown-5m-3", Series: "btc-up-or-down-5m", Cond: "c3", Token0: "t3", Outcome: 0, EndT: (baseT+1_200_000)/1000 + 300,
			P: 0.68, Ask: 0.52, FeeRate: 0.05, Edge: 0.14, KSrc: "exact", Tau: 200, Winner: 0, MinSize: 5},
	}
	feed := &Feed{
		LastSpotT: func(sym string, atMs int64) (int64, bool, error) {
			if atMs >= baseT+1_200_000 {
				return atMs - 30_000, true, nil // 心跳滞后 30 秒 → 超时
			}
			return atMs - 1000, true, nil
		},
		NextBook: func(tok string, atMs, endMs int64) (ds.Book, bool, error) {
			switch tok {
			case "t1":
				return ds.Book{Asks: []ds.BookLevel{{Price: 0.56, Size: 100}}}, true, nil
			case "t2":
				// Outcome=1（Down）吃 Up 的 Bids 镜像：1 - 0.50 = 0.50
				return ds.Book{Bids: []ds.BookLevel{{Price: 0.50, Size: 100}}}, true, nil
			}
			return ds.Book{}, false, nil
		},
	}

	cfg := DefaultConfig()
	cfg.OrderUSD = 20
	rep := requireEvaluation(t, sigs, cfg, feed)

	if rep.RawSignals != 4 || rep.FilteredSignals != 3 || rep.UniqueMarkets != 3 {
		t.Fatalf("counts %+v", rep)
	}
	if rep.Overall.Resolved != 3 || rep.Overall.Wins != 2 {
		t.Fatalf("overall %+v", rep.Overall)
	}
	if rep.Replay.Executed != 2 || rep.Replay.Wins != 1 || rep.Replay.Losses != 1 || rep.Replay.SkippedStale != 1 {
		t.Fatalf("replay %+v", rep.Replay)
	}
	if math.Abs(rep.Replay.AvgSlippage-0.005) > 1e-6 {
		t.Fatalf("avg slippage=%f want 0.005", rep.Replay.AvgSlippage)
	}
	if len(rep.Replay.Curve) != 2 {
		t.Fatalf("curve len=%d", len(rep.Replay.Curve))
	}
	if len(rep.ByEdge) == 0 || len(rep.ByAsk) == 0 {
		t.Fatalf("expected ByEdge/ByAsk breakdown")
	}
	for _, split := range [][]ReplayBucket{rep.Replay.ByEdge, rep.Replay.ByAsk} {
		if len(split) != 1 || split[0].Executed != rep.Replay.Executed || split[0].NetPnL != rep.Replay.NetPnL {
			t.Fatalf("replay attribution %+v, expected %d fills and net %f", split, rep.Replay.Executed, rep.Replay.NetPnL)
		}
	}

	// Maker 模式测试（0 手续费，需后续快照卖一穿越我方买一）
	feed.BooksInRange = func(tok string, fromMs, toMs int64) ([]ds.Book, error) {
		if tok == "t1" {
			return []ds.Book{{Time: time.UnixMilli(fromMs + 1), Bids: []ds.BookLevel{{Price: 0.50, Size: 50}}, Asks: []ds.BookLevel{{Price: 0.52, Size: 50}}}}, nil
		}
		return nil, nil
	}
	feed.NextBook = func(tok string, atMs, endMs int64) (ds.Book, bool, error) {
		if tok == "t1" {
			return ds.Book{Bids: []ds.BookLevel{{Price: 0.53, Size: 50}}, Asks: []ds.BookLevel{{Price: 0.56, Size: 100}}}, true, nil
		}
		return ds.Book{}, false, nil
	}
	mcfg := DefaultConfig()
	mcfg.ExecMode = "maker"
	mcfg.OrderUSD = 20
	mrep := requireEvaluation(t, sigs[:1], mcfg, feed)
	if mrep.Replay.Executed != 1 || mrep.Replay.TotalFees != 0 || mrep.Replay.Wins != 1 {
		t.Fatalf("maker replay %+v", mrep.Replay)
	}
	if len(mrep.Replay.ByEdge) != 1 || mrep.Replay.ByEdge[0].NetPnL != mrep.Replay.NetPnL {
		t.Fatalf("maker attribution %+v", mrep.Replay.ByEdge)
	}
}

func TestReplayCostAfterDepth(t *testing.T) {
	s := Signal{T: 1_700_000_000_000, EndT: 1_700_000_060, Token0: "up", P: .7, Ask: .5, Edge: .2, Winner: 0, FeeRate: .05}
	for _, tc := range []struct {
		size, cap float64
		executed  int
	}{{40, 20, 0}, {40, 20.5, 1}, {10, 6, 1}} {
		cfg := DefaultConfig()
		cfg.MaxAssetUSD = tc.cap
		feed := &Feed{NextBook: func(string, int64, int64) (ds.Book, bool, error) {
			return ds.Book{Asks: []ds.BookLevel{{Price: .5, Size: tc.size}}}, true, nil
		}}
		r := requireEvaluation(t, []Signal{s}, cfg, feed).Replay
		if r.Executed != tc.executed || r.SkippedRisk != 1-tc.executed {
			t.Errorf("size %g cap %g: %+v", tc.size, tc.cap, r)
		}
	}
}

func TestMakerBudgetAndDepth(t *testing.T) {
	base := int64(1_700_000_000_000)
	var signals []Signal
	for i, token := range []string{"a", "b", "c"} {
		at := base + []int64{0, 10_000, 60_000}[i]
		signals = append(signals, Signal{ID: int64(i + 1), T: at, Cond: token, Token0: token, Series: "btc-up-or-down-5m", EndT: at/1000 + 60, P: .7, Ask: .55, Edge: .15, Winner: 0})
	}
	cfg := DefaultConfig()
	cfg.ExecMode = "maker"
	cfg.MaxAssetUSD = 20
	feed := &Feed{NextBook: func(_ string, at, _ int64) (ds.Book, bool, error) {
		return ds.Book{Time: time.UnixMilli(at), Bids: []ds.BookLevel{{Price: .5, Size: 40}}, Asks: []ds.BookLevel{{Price: .55, Size: 40}}}, true, nil
	},
		BooksInRange: func(token string, from, _ int64) ([]ds.Book, error) {
			if token == "a" {
				return nil, nil
			}
			return []ds.Book{{Time: time.UnixMilli(from + 100), Asks: []ds.BookLevel{{Price: .49, Size: 1}, {Price: .51, Size: 40}}}}, nil
		}}
	r := requireEvaluation(t, signals, cfg, feed).Replay
	if len(r.Trades) != 3 || r.Trades[1].SkipReason != "risk_cap" || r.Trades[0].ID != 3 || r.Trades[0].Shares != 1 || r.SkippedRisk != 1 || r.SkippedNoFill != 1 || r.Executed != 1 || r.TotalGross != .5 || r.FinalEquity != 1000.5 {
		t.Errorf("replay: %+v", r)
	}
	cfg.MaxAssetUSD = 0
	// 仓位函数限制单笔不超过权益的一半，再挂一笔未穿价委托占满另一半。
	cfg.InitialCash = 20
	another := signals[0]
	another.ID, another.Cond = 4, "another"
	r = requireEvaluation(t, append([]Signal{another}, signals...), cfg, feed).Replay
	if r.Executed != 1 || r.FinalEquity != 20.5 {
		t.Errorf("cash: %+v", r)
	}
}

func TestMakerSharedDepthAndRelease(t *testing.T) {
	base := int64(1_700_000_000_000)
	cfg := DefaultConfig()
	cfg.ExecMode = "maker"
	cfg.FirstPerMarket = false
	cfg.MaxAssetUSD = 41
	s := Signal{ID: 1, T: base, Cond: "a", Token0: "a", P: .7, Ask: .55, Edge: .15, EndT: base/1000 + 60}
	second, third := s, s
	second.ID, second.T = 2, base+1000
	third.ID, third.T, third.Token0 = 3, base+10000, "b"
	feed := &Feed{
		NextBook: func(_ string, at, _ int64) (ds.Book, bool, error) {
			return ds.Book{Time: time.UnixMilli(at), Bids: []ds.BookLevel{{Price: .5, Size: 100}}, Asks: []ds.BookLevel{{Price: .55, Size: 100}}}, true, nil
		},
		BooksInRange: func(token string, from, _ int64) ([]ds.Book, error) {
			at, size := base+5000, 2.
			if token == "b" {
				at, size = from+1, 40
			}
			return []ds.Book{{Time: time.UnixMilli(at), Asks: []ds.BookLevel{{Price: .5, Size: size}}}}, nil
		}}
	r := requireEvaluation(t, []Signal{s, second, third}, cfg, feed).Replay
	if r.Executed != 2 || r.SkippedNoFill != 1 || r.TotalGross != 21 || r.FinalEquity != 1021 {
		t.Fatalf("shared depth and released budget: %+v", r)
	}
}

func TestReplayUsesKnownBookBeforeFuture(t *testing.T) {
	base := int64(1_700_000_000_000)
	cfg := DefaultConfig()
	cfg.MaxAssetUSD, cfg.DelayMs = 20, 0
	a := Signal{ID: 1, T: base, Cond: "a", Token0: "a", Series: "btc-up-or-down-5m", EndT: base/1000 + 60, P: .7, Ask: .55, Edge: .15}
	b := a
	b.ID, b.T, b.Cond, b.Token0, b.EndT = 2, base+10_000, "b", "b", base/1000+45
	book := func(at int64, ask float64) ds.Book {
		return ds.Book{Time: time.UnixMilli(at), Bids: []ds.BookLevel{{Price: .5, Size: 100}}, Asks: []ds.BookLevel{{Price: ask, Size: 100}}}
	}
	var known, future bool
	feed := &Feed{
		LastSpotT: func(_ string, at int64) (int64, bool, error) { return at, true, nil },
		PrevBook: func(token string, at int64) (ds.Book, bool, error) {
			return book(at-1000, .55), token == "b" || known, nil
		},
		NextBook: func(token string, _, _ int64) (ds.Book, bool, error) {
			return book(base+30000, .58), token == "a" && future, nil
		},
		BooksInRange: func(token string, from, _ int64) ([]ds.Book, error) {
			if token == "b" {
				return []ds.Book{book(from+1, .49)}, nil
			}
			if future && from <= base+30000 {
				return []ds.Book{book(base+30000, .58)}, nil
			}
			return nil, nil
		},
	}
	for _, mode := range []string{"maker", "taker"} {
		cfg.ExecMode = mode
		for _, tc := range []struct{ known, future bool }{{true, false}, {true, true}, {false, true}} {
			known, future = tc.known, tc.future
			r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay
			if len(r.Trades) != 2 || (r.Trades[0].SkipReason == "risk_cap") != known || (r.Trades[1].SkipReason == "risk_cap") == known || (mode == "taker" && known && r.Trades[1].FillAvg != .55) {
				t.Errorf("%s known=%t future=%t: %+v", mode, known, future, r.Trades)
			}
		}
	}
}

func TestReplayUnresolvedReservesBudget(t *testing.T) {
	base := int64(1_700_000_000_000)
	cfg := DefaultConfig()
	cfg.ExecMode, cfg.MaxAssetUSD, cfg.DelayMs = "maker", 20, 0
	a := Signal{ID: 1, T: base, Cond: "a", Token0: "a", Series: "btc-up-or-down-5m", EndT: base/1000 + 60, P: .7, Ask: .55, Edge: .15}
	b, c := a, a
	b.ID, b.T, b.Cond, b.Token0, b.EndT = 2, base+10_000, "b", "b", base/1000+30
	c.ID, c.T, c.Cond, c.Token0, c.EndT = 3, base+60_000, "c", "c", base/1000+90
	fillA := false
	feed := &Feed{
		PrevBook: func(_ string, at int64) (ds.Book, bool, error) {
			return ds.Book{Time: time.UnixMilli(at), Bids: []ds.BookLevel{{Price: .5, Size: 40}}, Asks: []ds.BookLevel{{Price: .55, Size: 40}}}, true, nil
		},
		BooksInRange: func(token string, from, _ int64) ([]ds.Book, error) {
			if token == "a" && !fillA {
				return nil, nil
			}
			return []ds.Book{{Time: time.UnixMilli(from + 1), Asks: []ds.BookLevel{{Price: .49, Size: 40}}}}, nil
		},
	}
	for _, winner := range []int{0, -1} {
		a.Winner = winner
		r := requireEvaluation(t, []Signal{a, b, c}, cfg, feed).Replay
		if len(r.Trades) != 3 || r.Trades[2].SkipReason != "no_fill" || r.Trades[1].SkipReason != "risk_cap" || r.Trades[0].Status != "filled" {
			t.Errorf("winner=%d: %+v", winner, r.Trades)
		}
	}
	fillA = true
	r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay
	if len(r.Trades) != 2 || r.Pending != 1 || r.PendingCost != 20 || r.Trades[1].Status != "pending" || r.Trades[1].Gross != 20 || r.Trades[0].SkipReason != "risk_cap" || r.Wins+r.Losses != 0 || r.NetPnL != 0 || r.FinalEquity != cfg.InitialCash || len(r.ByDay) != 0 {
		t.Errorf("unsettled fill: %+v", r)
	}
}

func TestReplayTakerSharedDepth(t *testing.T) {
	base := int64(1_700_000_000_000)
	cfg := DefaultConfig()
	cfg.FirstPerMarket = false
	a := Signal{ID: 1, T: base, Cond: "a", Token0: "a", Series: "btc-up-or-down-5m", EndT: base/1000 + 120, P: .7, Ask: .5, Edge: .2}
	b := a
	b.ID, b.T = 2, base+30000
	book := ds.Book{Time: time.UnixMilli(base), Asks: []ds.BookLevel{{Price: .5, Size: 40}}, Bids: []ds.BookLevel{{Price: .5, Size: 40}}}
	feed := &Feed{
		LastSpotT: func(_ string, at int64) (int64, bool, error) { return at, true, nil },
		PrevBook:  func(_ string, at int64) (ds.Book, bool, error) { return book, book.Time.UnixMilli() <= at, nil },
		NextBook:  func(string, int64, int64) (ds.Book, bool, error) { return book, true, nil },
	}
	for _, at := range []int64{base, base + 40000} {
		book.Time = time.UnixMilli(at)
		r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay
		if r.Executed != 1 || r.TotalGross != 20 || r.SkippedNoFill != 1 || r.Trades[0].SkipReason != "no_fill" || book.Asks[0].Size != 40 {
			t.Errorf("snapshot %d reused: %+v", at, r.Trades)
		}
	}
	// 镜像方向使用独立深度。
	b.Outcome = 1
	if r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay; r.Executed != 2 || r.TotalGross != 40 {
		t.Errorf("opposite side: %+v", r.Trades)
	}
	b.Outcome = 0
	// 前单含费超限时不得消耗深度。
	cfg.MaxAssetUSD = 20
	a.FeeRate = .05
	if r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay; r.SkippedRisk != 1 || r.Executed != 1 || r.Trades[0].Shares != 40 {
		t.Errorf("rejected: %+v", r.Trades)
	}
	a.FeeRate, cfg.MaxAssetUSD = 0, 100
	book.Asks[0].Size = 50
	if r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay; r.Executed != 2 || r.TotalGross != 25 || r.Trades[0].Shares != 10 || book.Asks[0].Size != 50 {
		t.Errorf("partial level: %+v", r.Trades)
	}
	book.Asks[0].Size = 40
	book.Asks = append(book.Asks, ds.BookLevel{Price: .60, Size: 10})
	if r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay; r.Executed != 2 || r.TotalGross != 26 || r.Trades[0].FillAvg != .60 || r.Trades[0].Shares != 10 {
		t.Errorf("remaining levels: %+v", r.Trades)
	}
	feed.PrevBook = func(_ string, at int64) (ds.Book, bool, error) {
		snapshot := book
		snapshot.Time = time.UnixMilli(at)
		return snapshot, true, nil
	}
	if r := requireEvaluation(t, []Signal{a, b}, cfg, feed).Replay; r.Executed != 2 || r.TotalGross != 40 {
		t.Errorf("new snapshot: %+v", r.Trades)
	}
}

func TestReplayChecksHeartbeatAtPricing(t *testing.T) {
	base := int64(1_700_000_000_000)
	s := Signal{ID: 1, T: base, Cond: "a", Token0: "a", Series: "btc-up-or-down-5m", EndT: base/1000 + 60, P: .7, Ask: .55, Edge: .15}
	cfg := DefaultConfig()
	feed := &Feed{
		LastSpotT: func(string, int64) (int64, bool, error) { return base, true, nil },
		NextBook: func(string, int64, int64) (ds.Book, bool, error) {
			return ds.Book{Time: time.UnixMilli(base + 30000), Bids: []ds.BookLevel{{Price: .5, Size: 40}}, Asks: []ds.BookLevel{{Price: .55, Size: 40}}}, true, nil
		},
		BooksInRange: func(_ string, from, _ int64) ([]ds.Book, error) {
			return []ds.Book{{Time: time.UnixMilli(from), Asks: []ds.BookLevel{{Price: .49, Size: 40}}}}, nil
		},
	}
	for _, mode := range []string{"maker", "taker"} {
		cfg.ExecMode = mode
		r := requireEvaluation(t, []Signal{s}, cfg, feed).Replay
		if r.SkippedStale != 1 || r.Executed != 0 || r.Trades[0].SkipReason != "stale" {
			t.Errorf("%s: %+v", mode, r.Trades)
		}
	}
}
