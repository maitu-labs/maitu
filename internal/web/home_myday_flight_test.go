package web

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 沿用原先的逐项口径：独立回放账户取现金，按报价与昨收算各行和合计，连空原因、行序、来源一起比较。
func TestMyDayMatchesSerialHoldings(t *testing.T) {
	f := newHoldingsFixture(t)
	now := time.Now().In(ds.Shanghai)
	f.srv.now = func() time.Time { return now }
	cash := f.cash(t)
	stamp := now.Format(time.DateTime)
	want := &mydayResponse{
		AsOf: now.Format(time.RFC3339), Counts: map[string]int{"mine": 2, "hold": 2}, Sources: map[string]any{},
	}
	var value, pnl, prev float64
	add := func(kind, code, name string, qty, price, pre float64) {
		f.quotes[code] = LiveQuote{Price: price, PreClose: pre, Open: pre, Time: stamp, Date: now.Format(time.DateOnly)}
		v, d := qty*price, qty*(price-pre)
		want.Rows = append(want.Rows, mydayRow{
			Kind: kind, Code: code, Name: name, Group: "hold", Qty: qty, Price: &price, PreClose: &pre, Pct: floatPtr(price/pre - 1),
			QuoteTime: stamp, Value: &v, DayPnL: &d, Reasons: []mydayReason{},
		})
		value += v
		pnl += d
		prev += qty * pre
	}
	add(ds.KindStock, "600000", "浦发银行", 1000, 10.5, 10.2)
	add(ds.KindFund, "510300", "沪深300ETF", 10000, 4.1, 4.05)
	want.Holdings = mydayHoldings{Available: true, Accounts: 1, Count: 2, Value: &value, DayPnL: &pnl,
		DayPnLPct: floatPtr(pnl / prev), Equity: floatPtr(cash + value), StockWeight: floatPtr(value / (cash + value))}
	got, err := f.srv.loadMyDay(t.Context())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("myday = %+v, %v, want %+v", got, err, want)
	}
}

// sharedLoad 在登记好等待方后才检查 Done。用这个信号控制放行，避免靠 sleep 猜测是否已发生并发。
type mydayWaiter struct {
	context.Context
	ready chan struct{}
	once  sync.Once
}

func (w *mydayWaiter) Done() <-chan struct{} {
	w.once.Do(func() { close(w.ready) })
	return w.Context.Done()
}

func TestMyDaySharesColdReadAndOverlapsQuotes(t *testing.T) {
	f := newHoldingsFixture(t)
	s := f.srv
	c := &s.home.myday
	var calls atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	fetch := s.home.quotes
	s.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		if calls.Add(1) == 1 {
			close(start)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return fetch(ctx, items, now)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := s.loadMyDay(ctx); first <- err }()
	select {
	case <-start:
	case err := <-first:
		t.Fatalf("未取报价就返回: %v", err)
	}
	w := &mydayWaiter{Context: t.Context(), ready: make(chan struct{})}
	result := make(chan *mydayResponse, 1)
	go func() { md, _ := s.loadMyDay(w); result <- md }()
	select {
	case <-w.ready:
	case <-result:
		close(release)
		t.Fatal("第二路没有等待在途报价")
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("首路未独立取消: %v", err)
	}

	// 报价保持阻塞，观察两只证券的日线是否都已读完。只判断完成顺序，不比较耗时。
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		n := len(c.base)
		c.mu.Unlock()
		if n == 2 {
			break
		}
		select {
		case <-tick.C:
		case <-result:
			close(release)
			t.Fatal("报价结束前未读完基准")
		}
	}
	close(release)
	got := <-result
	again, err := s.loadMyDay(t.Context())
	if got == nil || got != again || err != nil || len(got.Rows) != 2 || got.Sources["quotes"] != nil || calls.Load() != 1 {
		t.Fatalf("合并冷读和回落请求: %p %p %v, 报价 %d 次", got, again, err, calls.Load())
	}
}

func TestMyDayInvalidationFencesLateResponse(t *testing.T) {
	f := newHoldingsFixture(t)
	s := f.srv
	c := &s.home.myday
	var calls atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	fetch := s.home.quotes
	s.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		if calls.Add(1) == 1 {
			close(start)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, errors.New("旧报价失败")
		}
		return fetch(ctx, items, now)
	}
	old := make(chan *mydayResponse, 1)
	go func() { md, _ := s.loadMyDay(t.Context()); old <- md }()
	select {
	case <-start:
	case <-old:
		t.Fatal("未取报价")
	}
	c.invalidateBase("")
	fresh, err := s.loadMyDay(t.Context())
	close(release)
	late := <-old
	hit, hitErr := s.loadMyDay(t.Context())
	if err != nil || hitErr != nil || late == nil || fresh == nil || late.Sources["quotes"] == nil || fresh.Sources["quotes"] != nil || hit != fresh || calls.Load() != 2 {
		t.Fatalf("旧请求不能覆盖新结果: %p %p %p %v %v, 报价 %d 次", late, fresh, hit, err, hitErr, calls.Load())
	}
	c.invalidateQuotes()
	if newer, err := s.loadMyDay(t.Context()); err != nil || newer == fresh || calls.Load() != 3 {
		t.Fatalf("全市场扫描后应重新取报价: %v, 报价 %d 次", err, calls.Load())
	}
}
