package pmtrade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/pmsim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type fakeSrc struct{ book ds.Book }

func (f *fakeSrc) Name() string { return "fake" }
func (f *fakeSrc) Events(context.Context, ds.PMEventQuery) ([]ds.PMEvent, error) {
	return nil, nil
}
func (f *fakeSrc) EventsAfter(context.Context, ds.PMEventQuery, string) ([]ds.PMEvent, string, error) {
	return nil, "", nil
}
func (f *fakeSrc) Search(context.Context, string, int) ([]ds.PMEvent, error) { return nil, nil }
func (f *fakeSrc) PriceHistory(context.Context, string, int64, int64, int) ([]ds.PricePoint, error) {
	return nil, nil
}
func (f *fakeSrc) Book(_ context.Context, tok string) (ds.Book, error) {
	b := f.book
	b.Token = tok
	return b, nil
}
func (f *fakeSrc) Books(_ context.Context, toks []string) ([]ds.Book, error) {
	var out []ds.Book
	for _, t := range toks {
		b := f.book
		b.Token = t
		out = append(out, b)
	}
	return out, nil
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestConcurrentBrokersRespectAccountLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cash  float64
		daily float64
	}{
		{name: "cash", cash: 30, daily: 500},
		{name: "daily", cash: 1000, daily: 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "orders.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			now := time.Now()
			ev := ds.PMEvent{ID: "event", Slug: "test-market", Markets: []ds.PMMarket{{
				ConditionID: "market", Tokens: []string{"yes", "no"}, Outcomes: []string{"Yes", "No"}, Winner: -1,
			}}}
			if err := st.SavePMEvents(ctx, []ds.PMEvent{ev}, now); err != nil {
				t.Fatal(err)
			}
			params := pmsim.DefaultParams()
			params.MaxDailyUSD = tc.daily
			id, err := st.CreatePMSimAccount(ctx, store.PMSimAccount{Cash: tc.cash, Params: params}, now)
			if err != nil {
				t.Fatal(err)
			}
			const count = 20
			entered, release := make(chan struct{}, count), make(chan struct{})
			done := make(chan error, count)
			for range count {
				b := NewSim(st, nil)
				b.now = func() time.Time { return now }
				b.BookOf = func(ctx context.Context, _ string) (ds.Book, error) {
					entered <- struct{}{}
					select {
					case <-release:
						return ds.Book{Asks: []ds.BookLevel{{Price: .5, Size: 100}}}, nil
					case <-ctx.Done():
						return ds.Book{}, ctx.Err()
					}
				}
				go func() {
					_, err := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Side: pmsim.Buy, Amount: 10})
					done <- err
				}()
			}
			for range count {
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("orders did not reach the book lookup")
				}
			}
			close(release)
			for range count {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
			orders, err := st.PMSimOrders(ctx, id)
			if err != nil || len(orders) != count {
				t.Fatalf("want %d decisions, got %d: %v", count, len(orders), err)
			}
			var spent float64
			for _, o := range orders {
				spent += o.Fill.Gross
			}
			if !near(spent, 30) {
				t.Fatalf("filled %.2f, want 30.00", spent)
			}
		})
	}
}

func TestSimBroker(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 26, 8, 5, 0, 0, time.Local)
	mk := ds.PMMarket{ConditionID: "c1", Question: "BTC up?", Outcomes: []string{"Up", "Down"}, Tokens: []string{"up", "dn"},
		Prices: []float64{0.5, 0.5}, Start: now.Add(-5 * time.Minute), End: now.Add(10 * time.Minute), MinSize: 5, FeeRate: 0.05, FeeExp: 1, Winner: -1}
	ev := ds.PMEvent{ID: "e1", Slug: "btc-updown-15m-1", Title: "BTC", Series: "s", End: mk.End, Markets: []ds.PMMarket{mk}}
	if err := st.SavePMEvents(ctx, []ds.PMEvent{ev}, now); err != nil {
		t.Fatal(err)
	}
	src := &fakeSrc{book: ds.Book{Time: now,
		Bids: []ds.BookLevel{{Price: 0.49, Size: 100}},
		Asks: []ds.BookLevel{{Price: 0.50, Size: 20}, {Price: 0.52, Size: 100}}}}
	b := NewSim(st, src)
	b.now = func() time.Time { return now }
	p := pmsim.DefaultParams()
	id, err := st.CreatePMSimAccount(ctx, store.PMSimAccount{Name: "t", Cash: 100, Params: p}, now)
	if err != nil {
		t.Fatal(err)
	}
	// 试算不入账
	o, err := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Buy, Amount: 20, DryRun: true})
	if err != nil || o.ID != 0 || o.Status != pmsim.StatusFilled {
		t.Fatalf("dry %+v %v", o, err)
	}
	// 买 Up 20 美元：20 股 @0.50 = 10，再 10/0.52 = 19.23 股
	o, err = b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Buy, Amount: 20})
	if err != nil || o.ID == 0 || o.Status != pmsim.StatusFilled || o.Fill.Shares != 39.23 {
		t.Fatalf("buy %+v %v", o, err)
	}
	// 不在同步系列里的事件：成交后自动关注（让同步器刷新结果）
	if w, _ := st.PMWatched(ctx); len(w) != 1 || w[0] != ev.Slug {
		t.Fatalf("auto watch %v", w)
	}
	// 卖出超过持仓：拒单并记账
	o, err = b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Sell, Shares: 50})
	if err != nil || o.Status != pmsim.StatusRejected || o.ID == 0 {
		t.Fatalf("oversell %+v %v", o, err)
	}
	// 买 Down 5 股：Down 卖价 = 1 − 0.49 = 0.51
	o, err = b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 1, Side: pmsim.Buy, Shares: 5})
	if err != nil || !near(o.Fill.Avg(), 0.51) {
		t.Fatalf("buy down %+v %v", o, err)
	}
	// 低于最小下单
	if o, _ := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 1, Side: pmsim.Buy, Shares: 2}); o.Status != pmsim.StatusRejected || o.Reason != "可成交 2.00 股，低于最小下单 5 股" {
		t.Fatalf("min size %+v", o)
	}
	// 单市场上限 100：已有成本约 22.6，再买 80 超限
	if o, _ := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Buy, Amount: 49}); o.Status != pmsim.StatusFilled {
		t.Fatalf("within limit %+v", o)
	}
	if o, _ := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Buy, Amount: 40}); o.Status != pmsim.StatusRejected {
		t.Fatalf("market limit %+v", o)
	}
	// 全局熔断
	if err := SetGlobalHalt(ctx, st, true); err != nil {
		t.Fatal(err)
	}
	if o, _ := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 1, Side: pmsim.Buy, Shares: 5}); o.Status != pmsim.StatusRejected {
		t.Fatalf("halt %+v", o)
	}
	_ = SetGlobalHalt(ctx, st, false)
	// 无效请求：返回错误、不记账
	if _, err := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 5, Side: pmsim.Buy, Shares: 5}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid outcome %v", err)
	}

	v, err := b.Account(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.State.Positions) != 2 || v.State.Orders != 3 || len(v.Orders) != 7 {
		t.Fatalf("view %+v orders %d", v.State, len(v.Orders))
	}
	if v.Equity == nil || math.Abs(*v.Equity-(v.State.Cash+v.State.Positions[0].Shares*.49+v.State.Positions[1].Shares*.50)) > 0.006 {
		// 估值：Up 按买一 0.49，Down 按 1 − 0.50 = 0.50
		t.Fatalf("equity %+v", v)
	}
	cashBefore := v.State.Cash
	upShares := 0.0
	for _, p := range v.State.Positions {
		if p.Outcome == 0 {
			upShares = p.Shares
		}
	}
	// 结算：Up 赢
	mk.Closed, mk.Winner = true, 0
	ev.Closed, ev.Markets = true, []ds.PMMarket{mk}
	if err := st.SavePMEvents(ctx, []ds.PMEvent{ev}, now); err != nil {
		t.Fatal(err)
	}
	v, _ = b.Account(ctx, id)
	if !near(v.State.Cash, cashBefore+upShares) || !v.State.Positions[0].Settled || v.Equity == nil || math.Abs(*v.Equity-v.State.Cash) > 0.006 {
		t.Fatalf("settled %+v", v.State)
	}
	if !near(v.State.Cash, 100+v.State.Realized) {
		t.Fatalf("conservation cash %v realized %v", v.State.Cash, v.State.Realized)
	}
	// 已结束的市场不能再下单
	if o, _ := b.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Outcome: 0, Side: pmsim.Buy, Shares: 5}); o.Status != pmsim.StatusRejected {
		t.Fatalf("closed market %+v", o)
	}
}

func TestSimProposalApprovalKeepsOrderAndDecisionTogether(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "proposal.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 15, 45, 0, 0, time.UTC)
	event := ds.PMEvent{ID: "e1", Slug: "btc-updown-15m-1", End: now.Add(time.Minute),
		Markets: []ds.PMMarket{{ConditionID: "c1", Outcomes: []string{"Up", "Down"}, Tokens: []string{"up", "down"}, End: now.Add(time.Minute), Winner: -1}}}
	if err := st.SavePMEvents(ctx, []ds.PMEvent{event}, now); err != nil {
		t.Fatal(err)
	}
	account, err := st.CreatePMSimAccount(ctx, store.PMSimAccount{Name: "sim", Cash: 100, Params: pmsim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	expires := now.Add(30 * time.Second)
	newProposal := func(outcome int) int64 {
		t.Helper()
		id, err := st.AddPMProposal(ctx, store.PMProposal{Slug: event.Slug, Cond: "c1", Outcome: outcome,
			CreatedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), AccountID: account}, now)
		if err != nil || id == 0 {
			t.Fatalf("proposal %d: %v", id, err)
		}
		return id
	}
	proposalID := newProposal(0)
	book := ds.Book{Bids: []ds.BookLevel{{Price: .49, Size: 40}}, Asks: []ds.BookLevel{{Price: .5, Size: 40}}}
	req := OrderReq{Account: account, Slug: event.Slug, Cond: "c1", Side: pmsim.Buy, Amount: 5}
	entered, proceed := make(chan struct{}, 2), make(chan struct{})
	type result struct {
		order pmsim.Order
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		sim := NewSim(st, nil)
		sim.now = func() time.Time { return now }
		sim.BookOf = func(ctx context.Context, _ string) (ds.Book, error) {
			entered <- struct{}{}
			select {
			case <-proceed:
				return book, nil
			case <-ctx.Done():
				return ds.Book{}, ctx.Err()
			}
		}
		go func() {
			order, err := sim.PlaceProposal(ctx, proposalID, req)
			results <- result{order, err}
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("approvals did not reach matching")
		}
	}
	close(proceed)
	var orderID int64
	var conflicts int
	for range 2 {
		r := <-results
		switch {
		case r.err == nil && r.order.Status == pmsim.StatusFilled && r.order.ID > 0:
			orderID = r.order.ID
		case errors.Is(r.err, sql.ErrNoRows):
			conflicts++
		default:
			t.Fatalf("approval: %+v, %v", r.order, r.err)
		}
	}
	p, err := st.PMProposalByID(ctx, proposalID)
	if err != nil || conflicts != 1 || orderID == 0 || p.Status != "approved" || p.OrderID != orderID {
		t.Fatalf("approved proposal: %+v, %v, conflicts=%d, order=%d", p, err, conflicts, orderID)
	}
	orders, err := st.PMSimOrders(ctx, account)
	if err != nil || len(orders) != 1 || orders[0].ID != orderID {
		t.Fatalf("concurrent orders=%+v, error=%v", orders, err)
	}

	expiredID := newProposal(1)
	req.Outcome = 1
	sim := NewSim(st, nil)
	clock := now
	sim.now = func() time.Time { return clock }
	sim.BookOf = func(context.Context, string) (ds.Book, error) {
		clock = expires
		return book, nil
	}
	if _, err := sim.PlaceProposal(ctx, expiredID, req); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("approval expired during matching: %v", err)
	}
	orders, err = st.PMSimOrders(ctx, account)
	if err != nil || len(orders) != 1 {
		t.Fatalf("expired approval orders=%+v, error=%v", orders, err)
	}
	clock = now
	haltID := newProposal(0)
	req.Outcome = 0
	if err := SetGlobalHalt(ctx, st, true); err != nil {
		t.Fatal(err)
	}
	o, err := sim.PlaceProposal(ctx, haltID, req)
	if err != nil || o.ID == 0 || o.Status != pmsim.StatusRejected || o.Fill.Shares != 0 {
		t.Fatalf("circuit-breaker approval: %+v, %v", o, err)
	}
	p, err = st.PMProposalByID(ctx, haltID)
	if err != nil || p.Status != "approved" || p.OrderID != o.ID || p.Reason != o.Reason {
		t.Fatalf("rejected order decision: %+v, %v", p, err)
	}
}

type quoteSource struct {
	fakeSrc
	batch []ds.Book
	err   error
}

func (s *quoteSource) Books(context.Context, []string) ([]ds.Book, error) { return s.batch, s.err }

func TestAccountMissingQuotesAndCostLimits(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "pm.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Second)
	ev := ds.PMEvent{ID: "event", Slug: "btc-updown-5m-1", Markets: []ds.PMMarket{{ConditionID: "m", Tokens: []string{"up", "down"}, Outcomes: []string{"Up", "Down"}, Winner: -1, FeeRate: .05, FeeExp: 1}}}
	if err := st.SavePMEvents(ctx, []ds.PMEvent{ev}, now); err != nil {
		t.Fatal(err)
	}
	src := &quoteSource{fakeSrc: fakeSrc{book: ds.Book{Time: now, Asks: []ds.BookLevel{{Price: .5, Size: 100}}}}}
	sim := NewSim(st, src)
	for _, caps := range [][2]float64{{20, 100}, {100, 20}, {20.5, 20.5}} {
		params := pmsim.Params{MaxMarketUSD: caps[0], MaxAssetUSD: caps[1], MaxOrderUSD: 20, MaxDailyUSD: 20}
		id, err := st.CreatePMSimAccount(ctx, store.PMSimAccount{Cash: 100, Params: params}, now)
		if err != nil {
			t.Fatal(err)
		}
		order, err := sim.Place(ctx, OrderReq{Account: id, Slug: ev.Slug, Side: pmsim.Buy, Shares: 40})
		if err != nil {
			t.Fatal(err)
		}
		if caps[0] == 20 || caps[1] == 20 {
			if order.Status != pmsim.StatusRejected || order.Fill.Gross != 0 {
				t.Errorf("fee outside cap %v: %+v", caps, order)
			}
			continue
		}
		if order.Status != pmsim.StatusFilled {
			t.Fatal(order)
		}
		for _, tc := range []struct {
			name          string
			source        ds.PredictionSource
			mark, eq, pnl any
		}{
			{"disabled", nil, nil, nil, nil}, {"error", &quoteSource{err: errors.New("offline")}, nil, nil, nil}, {"missing", &quoteSource{batch: []ds.Book{{Token: "other"}}}, nil, nil, nil},
			{"empty", &quoteSource{batch: []ds.Book{{Token: "up", Time: now}}}, 0., 79.5, -20.5},
			{"bid", &quoteSource{batch: []ds.Book{{Token: "up", Time: now, Bids: []ds.BookLevel{{Price: .6, Size: 10}}}}}, .6, 103.5, 3.5},
		} {
			v, err := NewSim(st, tc.source).Account(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Equity, Unrealized any
				State              struct {
					Positions []struct {
						Mark     any
						MarkTime *time.Time
					}
				}
			}
			if err = json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			p := got.State.Positions[0]
			if got.Equity != tc.eq || got.Unrealized != tc.pnl || p.Mark != tc.mark || (p.Mark != nil && (p.MarkTime == nil || !p.MarkTime.Equal(now))) {
				t.Errorf("%s: %+v", tc.name, got)
			}
		}
	}
}
