package job

import (
	"context"
	"errors"
	ds "market-thermometer/internal/datasource"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestLiveQuoteHubSharesStockSamplingAndStopsOnUnsubscribe(t *testing.T) {
	var calls atomic.Int64
	h := NewLiveQuoteHub(nil, func(context.Context, string, string) (any, error) { return calls.Add(1), nil }, func() bool { return true })
	t.Cleanup(h.Close)
	h.stockEvery = 35 * time.Millisecond
	h.quoteIdleGrace = 10 * time.Millisecond
	a, stopA := h.Subscribe("quote:stock:600519")
	b, stopB := h.Subscribe("quote:stock:600519")
	for want := int64(1); want <= 3; want++ {
		for _, events := range []<-chan LiveEvent{a, b} {
			select {
			case event := <-events:
				if event.Type != "stock_quote" || event.Data != want {
					t.Fatalf("expected tick %d published once: %+v", want, event)
				}
			case <-time.After(time.Second):
				t.Fatalf("missing tick %d", want)
			}
		}
	}
	stopA()
	select {
	case event := <-b:
		if event.Data != int64(4) {
			t.Fatalf("remaining subscriber: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("remaining subscriber stopped receiving data")
	}
	stopB()
	h.wg.Wait()
	if got := calls.Load(); got != 4 {
		t.Fatalf("upstream called %d times for four shared events", got)
	}
}

func TestLiveQuoteHubNewsDoesNotDuplicateMixedSubscription(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	events, stop := h.Subscribe("news", "news:important")
	defer stop()
	h.PublishNews(ds.NewsItem{ID: "n1", Title: "重要", Importance: 2})
	select {
	case event := <-events:
		if event.Type != "news" {
			t.Fatalf("event=%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing news")
	}
	select {
	case event := <-events:
		t.Fatalf("duplicate news=%+v", event)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestLiveQuoteHubSummarizesLargeNewsBurst(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	events, stop := h.Subscribe("news")
	defer stop()
	for i := 0; i < 21; i++ {
		h.PublishNews(ds.NewsItem{ID: "n" + strconv.Itoa(i), Title: "快讯"})
	}
	select {
	case event := <-events:
		if event.Type != "news_summary" {
			t.Fatalf("event type=%q", event.Type)
		}
		data, ok := event.Data.(map[string]any)
		if !ok || data["topic"] != "news" || data["count"] != 21 || data["important"] != false {
			t.Fatalf("event=%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing burst summary")
	}
	select {
	case event := <-events:
		t.Fatalf("unexpected individual burst event=%+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLiveQuoteHubNewsSummaryCountsImportantTopic(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	allEvents, stopAll := h.Subscribe("news")
	importantEvents, stopImportant := h.Subscribe("news:important")
	defer stopAll()
	defer stopImportant()
	for i := 0; i < 21; i++ {
		importance := 0
		if i%4 == 0 {
			importance = 2
		}
		h.PublishNews(ds.NewsItem{ID: "summary-" + strconv.Itoa(i), Title: "快讯", Importance: importance, FirstSeen: int64(i + 1)})
	}
	for _, events := range []<-chan LiveEvent{allEvents, importantEvents} {
		select {
		case event := <-events:
			if event.Type != "news_summary" {
				t.Fatalf("event type=%q", event.Type)
			}
			data := event.Data.(map[string]any)
			if data["topic"] == "news" && (data["count"] != 21 || data["important"] != false || data["minFirstSeen"] != int64(1)) {
				t.Fatalf("news summary=%+v", data)
			}
			if data["topic"] == "news:important" && (data["count"] != 6 || data["important"] != true || data["minFirstSeen"] != int64(1)) {
				t.Fatalf("important summary=%+v", data)
			}
		case <-time.After(time.Second):
			t.Fatal("missing summary")
		}
	}
}

func TestLiveQuoteHubPublishesEveryNewsItemInBurst(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	events, stop := h.Subscribe("news")
	defer stop()
	for i := 0; i < 20; i++ {
		h.PublishNews(ds.NewsItem{ID: "batch-" + strconv.Itoa(i), Title: "快讯"})
	}
	seen := map[string]bool{}
	deadline := time.After(time.Second)
	for len(seen) < 20 {
		select {
		case event := <-events:
			if event.Type != "news" {
				t.Fatalf("event type=%q", event.Type)
			}
			item, ok := event.Data.(NewsEvent)
			if !ok {
				t.Fatalf("event data=%T", event.Data)
			}
			seen[item.ID] = true
		case <-deadline:
			t.Fatalf("received %d/20 news items", len(seen))
		}
	}
}

func TestLiveQuoteHubStockInitialSnapshotOutsideSession(t *testing.T) {
	var calls atomic.Int64
	h := NewLiveQuoteHub(nil, func(context.Context, string, string) (any, error) { return calls.Add(1), nil }, func() bool { return false })
	t.Cleanup(h.Close)
	h.stockEvery = 10 * time.Millisecond
	a, stop := h.Subscribe("quote:fund:513180")
	defer stop()
	select {
	case <-a:
	case <-time.After(time.Second):
		t.Fatal("missing initial quote")
	}
	select {
	case <-a:
		t.Fatal("upstream sampled outside of trading session")
	case <-time.After(50 * time.Millisecond):
	}
}

// 首帧只含先订阅的股票，基金加入后每个周期合并拉取一次，两个订阅各收到一条。
func TestLiveQuoteHubBatchesStockTopics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewLiveQuoteHub(nil, nil, func() bool { return true })
		defer h.Close()
		batches := make(chan []StockQuoteRequest, 4)
		var calls int // 只由轮询协程访问
		h.SetStockBatch(func(_ context.Context, requests []StockQuoteRequest) (map[string]any, error) {
			calls++
			batches <- requests
			return map[string]any{"stock:600519": calls, "fund:513180": -calls}, nil
		})
		nextBatch := func() []StockQuoteRequest {
			t.Helper()
			synctest.Wait() // 整批发布完再检查，避免在两个主题发布之间退订。
			if len(batches) != 1 {
				t.Fatalf("本轮批量请求数=%d，期望 1", len(batches))
			}
			return <-batches
		}
		checkQuote := func(ch <-chan LiveEvent, want int) {
			t.Helper()
			if len(ch) != 1 {
				t.Fatalf("quote %d: events=%d, want 1", want, len(ch))
			}
			if got := <-ch; got.Type != "stock_quote" || got.Data != want {
				t.Fatalf("event=%+v, want stock_quote %d", got, want)
			}
		}
		stock := StockQuoteRequest{Kind: "stock", Code: "600519"}
		fund := StockQuoteRequest{Kind: "fund", Code: "513180"}
		a, stopA := h.Subscribe("quote:stock:600519")
		defer stopA()
		if batch := nextBatch(); len(batch) != 1 || batch[0] != stock {
			t.Fatalf("首帧 requests=%+v", batch)
		}
		checkQuote(a, 1)

		b, stopB := h.Subscribe("quote:fund:513180")
		defer stopB()
		for cycle := 2; cycle <= 3; cycle++ {
			time.Sleep(h.stockEvery)
			batch := nextBatch()
			if len(batch) != 2 || !slices.Contains(batch, stock) || !slices.Contains(batch, fund) {
				t.Fatalf("batch %d: requests=%+v", cycle, batch)
			}
			checkQuote(a, cycle)
			checkQuote(b, -cycle)
		}
	})
}

func TestLiveExchangeReconnectsAndCancels(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	tries := 0
	reconnectLive(ctx, time.Millisecond, func() bool {
		tries++
		if tries == 4 {
			cancel()
		}
		return tries == 2
	})
	if tries != 4 {
		t.Fatalf("reconnect attempts: %d", tries)
	}
}

func TestDecodeLiveExchangeMessages(t *testing.T) {
	symbol, message := decodeBinanceLive([]byte(`{"e":"24hrTicker","E":1796043000000,"s":"BTCUSDT","c":"96250.1","P":"1.5"}`))
	tick, ok := message.Data.(CryptoTick)
	if !ok || symbol != "BTCUSDT" || tick.Price != 96250.1 || tick.Pct24h == nil || *tick.Pct24h != 1.5 {
		t.Fatalf("Binance ticker: %+v", message)
	}
	symbol, message = decodeOKXLive([]byte(`{"arg":{"channel":"candle1m","instId":"BTC-USDT"},"data":[["1796043000000","10","12","8","11","4","4","40","1"]]}`), map[string]string{"BTC-USDT": "BTCUSDT"}, nil)
	bar, ok := message.Data.(CryptoBar)
	if !ok || symbol != "BTCUSDT" || !bar.Closed || bar.Bar.Close != 11 || bar.Bar.Quote != 40 {
		t.Fatalf("OKX candle: %+v", message)
	}
}

// 批量报价返回错误（包括 web 层“HTTP 成功但解析出 0 条”）时，实时行情源健康必须记为失败、且不推送。
func TestLiveQuoteHubBatchErrorCountsAsFailure(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	h.SetStockBatch(func(_ context.Context, _ []StockQuoteRequest) (map[string]any, error) {
		return nil, errors.New("腾讯批量报价解析出 0 条（请求 1 只）")
	})
	h.stockEvery = 20 * time.Millisecond
	h.quoteIdleGrace = 10 * time.Millisecond // 下面的 wg.Wait 要等轮询器停，默认宽限 5 秒
	t.Cleanup(h.Close)
	ch, stop := h.Subscribe("quote:stock:600519")
	deadline := time.Now().Add(2 * time.Second)
	for h.QuoteStats().Samples < 2 {
		if time.Now().After(deadline) {
			t.Fatal("batch never sampled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	h.wg.Wait()
	for ev := range ch {
		if ev.Type == "stock_quote" {
			t.Fatalf("failed batch must not publish: %+v", ev)
		}
	}
	if s := h.QuoteStats(); s.Successes != 0 || s.LastErr == "" {
		t.Fatalf("failed batches must count as failures: %+v", s)
	}
}
