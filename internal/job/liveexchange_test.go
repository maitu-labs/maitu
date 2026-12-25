package job

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// hijackHandshake 完成 101 握手，返回裸连接供测试读写帧。
func hijackHandshake(t *testing.T, w http.ResponseWriter, r *http.Request) (*bufio.ReadWriter, func()) {
	t.Helper()
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return nil, func() {}
	}
	hash := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(hash[:]))
	_ = rw.Flush()
	return rw, func() { conn.Close() }
}

// readClientFrame 读完客户端一帧（掩码），避免服务端提前关连接。
func readClientFrame(rw *bufio.ReadWriter) error {
	_, err := readClientPayload(rw)
	return err
}

func readClientPayload(rw *bufio.ReadWriter) ([]byte, error) {
	header := make([]byte, 2)
	if _, err := io.ReadFull(rw, header); err != nil {
		return nil, err
	}
	n := int(header[1] & 0x7f)
	if n == 126 {
		ext := make([]byte, 2)
		if _, err := io.ReadFull(rw, ext); err != nil {
			return nil, err
		}
		n = int(ext[0])<<8 | int(ext[1])
	}
	frame := make([]byte, 4+n)
	if _, err := io.ReadFull(rw, frame); err != nil {
		return nil, err
	}
	for i := range n {
		frame[4+i] ^= frame[i%4]
	}
	return frame[4:], nil
}

// X1：现货 WS 主站 451 握手失败时短路并切换镜像；短路期内跳过主站。
func TestLiveExchangeBinanceFallsBackToMirrorOn451(t *testing.T) {
	var primaryCalls, mirrorCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
	}))
	defer primary.Close()
	payload := []byte(`{"e":"24hrTicker","E":1796043000000,"s":"BTCUSDT","c":"96250.1","P":"1.5"}`)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorCalls.Add(1)
		rw, closeConn := hijackHandshake(t, w, r)
		defer closeConn()
		if rw == nil || readClientFrame(rw) != nil {
			return
		}
		rw.Write([]byte{0x81, byte(len(payload))})
		rw.Write(payload)
		_ = rw.Flush()
	}))
	defer mirror.Close()
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	feed := exchangeFeed{
		source: "binance",
		urls:   []string{"ws" + strings.TrimPrefix(primary.URL, "http"), "ws" + strings.TrimPrefix(mirror.URL, "http")},
		args:   map[string]any{"method": "SUBSCRIBE", "params": []string{"btcusdt@ticker"}, "id": 1},
		decode: decodeBinanceLive,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !h.readExchange(ctx, feed, "") || primaryCalls.Load() != 1 || mirrorCalls.Load() != 1 {
		t.Fatalf("failover: primary=%d mirror=%d", primaryCalls.Load(), mirrorCalls.Load())
	}
	if !h.venueGate.Blocked(feed.urls[0], time.Now()) {
		t.Fatal("451 主站未短路")
	}
	if !h.readExchange(ctx, feed, "") || primaryCalls.Load() != 1 || mirrorCalls.Load() != 2 {
		t.Fatalf("blocked primary must be skipped: primary=%d mirror=%d", primaryCalls.Load(), mirrorCalls.Load())
	}
}

// X1：全部候选短路时等待恢复而不是空转重试，且不发请求。
func TestLiveExchangeAllBlockedWaitsWithoutRequests(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
	}))
	defer srv.Close()
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	feed := exchangeFeed{source: "binance", urls: []string{url}, args: map[string]any{}, decode: decodeBinanceLive}
	h.venueGate.Block(url, time.Now())
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if h.readExchange(ctx, feed, "") {
		t.Fatal("全部短路时不应收到数据")
	}
	if calls.Load() != 0 {
		t.Fatalf("短路地址仍被请求 %d 次", calls.Load())
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("应等待到期/ctx 取消，而不是立即返回空转")
	}
}

// RO1：真实币安 WS 夹具。24hrTicker 的 C（收盘时间，数字）与 c（收盘价，字符串）大小写冲突
// 导致整条消息解码失败；kline 的 L（数字）与 l（字符串）同样冲突，T/V/Q 会覆盖 t/v/q。
// 断言价格取 c、24h 涨跌幅取 P 而不是 p、K 线开盘时间取 t 而不是 T、成交量取 v 而不是 V。
func TestDecodeBinanceLiveRealFixtures(t *testing.T) {
	// 旧结构体（只声明 e/s/c/P/E 与 k.t/o/h/l/c/v/q/x），用于打印解码错误确认原因。
	type oldMsg struct {
		Event  string `json:"e"`
		Symbol string `json:"s"`
		Price  string `json:"c"`
		Pct    string `json:"P"`
		Time   int64  `json:"E"`
		Kline  struct {
			T int64  `json:"t"`
			O string `json:"o"`
			H string `json:"h"`
			L string `json:"l"`
			C string `json:"c"`
			V string `json:"v"`
			Q string `json:"q"`
			X bool   `json:"x"`
		} `json:"k"`
	}
	for _, tc := range []struct {
		file string
		typ  string
	}{
		{"binance_spot_ticker.json", "crypto_tick"},
		{"binance_perp_ticker.json", "crypto_tick"},
		{"binance_spot_kline.json", "crypto_bar"},
	} {
		raw, err := os.ReadFile("testdata/" + tc.file)
		if err != nil {
			t.Fatal(err)
		}
		var old oldMsg
		t.Logf("%s 旧结构体解码错误：%v", tc.file, json.Unmarshal(raw, &old))
		sym, ev := decodeBinanceLive(raw)
		if sym != "BTCUSDT" || ev.Type != tc.typ {
			t.Fatalf("%s：sym=%q type=%q，want BTCUSDT/%s", tc.file, sym, ev.Type, tc.typ)
		}
		switch data := ev.Data.(type) {
		case CryptoTick:
			wantPrice, wantPct := 52847.13, -11.120
			if tc.file == "binance_perp_ticker.json" {
				wantPrice, wantPct = 52836.90, -11.067
			}
			if math.Abs(data.Price-wantPrice) > 1e-9 {
				t.Fatalf("%s：price=%v want %v（取 c）", tc.file, data.Price, wantPrice)
			}
			if data.Pct24h == nil || math.Abs(*data.Pct24h-wantPct) > 1e-9 {
				t.Fatalf("%s：pct24h=%v want %v（取 P 而不是 p）", tc.file, data.Pct24h, wantPct)
			}
		case CryptoBar:
			k := data.Bar
			if k.T != 1796348400000 {
				t.Fatalf("%s：T=%d want 1796348400000（开盘时间 t 而不是收盘时间 T）", tc.file, k.T)
			}
			if math.Abs(k.Close-52836.69) > 1e-9 || math.Abs(k.Open-52754.22) > 1e-9 ||
				math.Abs(k.High-52878.01) > 1e-9 || math.Abs(k.Low-52742.23) > 1e-9 {
				t.Fatalf("%s：OHLC=%+v", tc.file, k)
			}
			if math.Abs(k.Volume-35.27555) > 1e-9 || math.Abs(k.Quote-1862608.58063210) > 1e-6 {
				t.Fatalf("%s：Volume=%v Quote=%v（取 v/q 而不是主动买入 V/Q）", tc.file, k.Volume, k.Quote)
			}
			if data.Closed {
				t.Fatalf("%s：x=false 不应为已收盘", tc.file)
			}
		default:
			t.Fatalf("%s：未知事件数据 %T", tc.file, ev.Data)
		}
	}
}

// RO1：hub 端到端——订阅 crypto:binance:spot/perp:BTCUSDT 后，真实夹具经 WS 推送
// 必须产生带 pct24h 的 crypto_tick 与开盘时间正确的 crypto_bar（修复前事件为 0）。
func TestLiveExchangeBinanceRealFixturesPublish(t *testing.T) {
	spotTicker, err := os.ReadFile("testdata/binance_spot_ticker.json")
	if err != nil {
		t.Fatal(err)
	}
	spotKline, err := os.ReadFile("testdata/binance_spot_kline.json")
	if err != nil {
		t.Fatal(err)
	}
	perpTicker, err := os.ReadFile("testdata/binance_perp_ticker.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		market  string
		payload [][]byte
		wantBar bool
	}{
		{"spot", [][]byte{spotTicker, spotKline}, true},
		{"perp", [][]byte{perpTicker}, false},
	} {
		t.Run(tc.market, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rw, closeConn := hijackHandshake(t, w, r)
				defer closeConn()
				if rw == nil || readClientFrame(rw) != nil {
					return
				}
				for _, p := range tc.payload {
					writeWSText(rw, p)
				}
				io.Copy(io.Discard, rw)
			}))
			defer srv.Close()
			h := NewLiveQuoteHub(nil, nil, func() bool { return false })
			defer h.Close()
			topic := "crypto:binance:" + tc.market + ":BTCUSDT"
			ch, stop := h.Subscribe(topic)
			defer stop()
			feed := exchangeFeed{source: "binance", market: tc.market, symbols: []string{"BTCUSDT"},
				urls: []string{"ws" + strings.TrimPrefix(srv.URL, "http")}, args: map[string]any{}, decode: decodeBinanceLive}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			go h.runExchange(ctx, feed, "")
			var gotTick, gotBar bool
			for !gotTick || (tc.wantBar && !gotBar) {
				select {
				case ev := <-ch:
					switch data := ev.Data.(type) {
					case CryptoTick:
						if data.Pct24h == nil {
							t.Fatalf("币安实时报价缺少 pct24h：%+v", data)
						}
						if data.Venue != "binance" || data.Market != tc.market {
							t.Fatalf("venue/market=%s/%s", data.Venue, data.Market)
						}
						gotTick = true
					case CryptoBar:
						if data.Bar.T != 1796348400000 {
							t.Fatalf("bar.T=%d want 开盘时间", data.Bar.T)
						}
						gotBar = true
					}
				case <-ctx.Done():
					t.Fatalf("10 秒内未收齐事件：tick=%v bar=%v", gotTick, gotBar)
				}
			}
		})
	}
}

// RO2：连接正常但消息全部不可解析（只有订阅回执）时，watchdog 超时推送一次
// crypto_unavailable（reason=已连接但无可解析行情）并记入源健康，然后断开重连。
//
// 不依赖墙钟节奏（-race 下调度慢、曾偶发失败）：服务端持续发回执直到测试结束，
// 等待上限放宽到 10 秒；源健康在推送之后才记录，轮询等它落地而不是立即断言。
func TestLiveExchangeWatchdogPublishesUnavailable(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw, closeConn := hijackHandshake(t, w, r)
		defer closeConn()
		if rw == nil || readClientFrame(rw) != nil {
			return
		}
		ack := []byte(`{"result":null,"id":1}`)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				writeWSText(rw, ack)
				if rw.Flush() != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()
	defer close(done)
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer h.Close()
	h.parseWatchdog = 100 * time.Millisecond
	ch, stop := h.Subscribe("crypto:binance:spot:BTCUSDT")
	defer stop()
	feed := exchangeFeed{source: "binance", market: "spot", symbols: []string{"BTCUSDT"},
		urls: []string{"ws" + strings.TrimPrefix(srv.URL, "http")}, args: map[string]any{}, decode: decodeBinanceLive}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go h.runExchange(ctx, feed, "")
	select {
	case ev := <-ch:
		u, ok := ev.Data.(CryptoUnavailable)
		if ev.Type != "crypto_unavailable" || !ok {
			t.Fatalf("首个事件应为 crypto_unavailable：%+v", ev)
		}
		if u.Reason != "已连接但无可解析行情" || u.Venue != "binance" || u.Market != "spot" || u.Symbol != "BTCUSDT" {
			t.Fatalf("unavailable=%+v", u)
		}
	case <-ctx.Done():
		t.Fatal("watchdog 未推送不可用事件")
	}
	// 源健康：该地址记录一次失败（HTTP 200 但无可解析行情）。
	host := strings.TrimPrefix(srv.URL, "http://")
	found := false
	for deadline := time.Now().Add(5 * time.Second); !found && time.Now().Before(deadline); {
		for _, item := range ds.SourceHealthSnapshot() {
			if item.Host == host && item.Failures > 0 && item.LastStatus == http.StatusOK {
				found = true
			}
		}
		if !found {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !found {
		t.Fatalf("源健康未记录 watchdog 失败：%+v", ds.SourceHealthSnapshot())
	}
	// 10 秒节流内不再重复推送。
	select {
	case ev := <-ch:
		t.Fatalf("节流窗口内重复推送：%+v", ev)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestLiveExchangeWatchdogAfterTick(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw, closeConn := hijackHandshake(t, w, r)
		defer closeConn()
		if rw == nil || readClientFrame(rw) != nil {
			return
		}
		writeWSText(rw, []byte(`{"e":"24hrTicker","E":1796043000000,"s":"BTCUSDT","c":"96250.1","P":"1.5"}`))
		// 后续只有 Pong 帧，底层 ReadMessage 持续刷新读超时。
		for rw.Flush() == nil {
			time.Sleep(20 * time.Millisecond)
			if _, err := rw.Write([]byte{0x8a, 0}); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer h.Close()
	h.parseWatchdog = 250 * time.Millisecond
	ch, stop := h.Subscribe("crypto:binance:perp:BTCUSDT")
	defer stop()
	feed := exchangeFeed{source: "binance", market: "perp", symbols: []string{"BTCUSDT"},
		urls: []string{"ws" + strings.TrimPrefix(srv.URL, "http")}, args: map[string]any{}, decode: decodeBinanceLive}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go h.runExchange(ctx, feed, "")
	for _, want := range []string{"crypto_tick", "crypto_unavailable", "crypto_tick"} {
		select {
		case ev := <-ch:
			if ev.Type != want {
				t.Fatalf("got %s, want %s", ev.Type, want)
			}
		case <-ctx.Done():
			t.Fatalf("未等到 %s", want)
		}
	}
}

func TestOKXPerpResubscribesOnlySilentSymbol(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	commands := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw, closeConn := hijackHandshake(t, w, r)
		defer closeConn()
		if rw == nil || readClientFrame(rw) != nil {
			return
		}
		go func() {
			for range 2 {
				cmd, err := readClientPayload(rw)
				if err != nil {
					return
				}
				commands <- string(cmd)
			}
		}()
		// BTC 一直活跃，ETH 只有强平推送，不能当成报价。
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeWSText(rw, []byte(`{"arg":{"channel":"tickers","instId":"BTC-USDT-SWAP"},"data":[{"last":"100","ts":"1796043000000"}]}`))
				writeWSText(rw, []byte(fmt.Sprintf(`{"arg":{"channel":"liquidation-orders"},"data":[{"instId":"ETH-USDT-SWAP","details":[{"bkPx":"100","posSide":"long","sz":"1","ts":"%d"}]}]}`, time.Now().UnixMilli())))
				if rw.Flush() != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()
	h := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer h.Close()
	h.parseWatchdog = 300 * time.Millisecond
	ch, stop := h.Subscribe("crypto:okx:perp:ETHUSDT")
	defer stop()
	feed := cryptoPerpFeeds("okx", []string{"BTCUSDT", "ETHUSDT"}, nil)[0]
	go h.dialExchange(ctx, feed, "ws"+strings.TrimPrefix(srv.URL, "http"), "")
	select {
	case ev := <-ch:
		if ev.Type != "crypto_unavailable" {
			t.Fatalf("got %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("BTC 持续推送时没有检测到 ETH 停更")
	}
	for _, op := range []string{"unsubscribe", "subscribe"} {
		select {
		case cmd := <-commands:
			if !strings.Contains(cmd, `"op":"`+op+`"`) || !strings.Contains(cmd, "ETH-USDT-SWAP") || strings.Contains(cmd, "BTC") || strings.Contains(cmd, "liquidation-orders") {
				t.Fatalf("应只重订 ETH ticker: %s", cmd)
			}
		case <-ctx.Done():
			t.Fatalf("没有发出 %s", op)
		}
	}
}
