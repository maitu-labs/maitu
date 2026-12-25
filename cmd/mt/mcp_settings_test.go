package main

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

func TestLocalMCPCollectionOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Crypto.Collect = config.CollectOff
	ctx := t.Context()
	if err = st.SaveAppConfig(ctx, cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = st.SaveKlines(ctx, "BTCUSDT", "1h", "binance", []ds.Kline{{T: time.Now().Add(-2 * time.Hour).UnixMilli(), Close: 98765}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_crypto_market_overview","arguments":{}}}
`
	var out strings.Builder
	if err = runMCP(ctx, []string{"-db", path}, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "采集已关闭") || strings.Contains(out.String(), "98765") {
		t.Fatal(out.String())
	}
}

type heldMCPTransport struct{ release chan struct{} }

func (h heldMCPTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	<-h.release
	return nil, r.Context().Err()
}

func TestMCPQueueTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := heldMCPTransport{make(chan struct{})}
		b := mcpBridge{target: "https://localhost", timeout: time.Second, client: &http.Client{Transport: tr}}
		in, w := io.Pipe()
		var out safeBuffer
		done := make(chan error, 1)
		go func() { done <- b.serve(context.Background(), in, &out) }()
		send := func(line string) {
			if _, err := io.WriteString(w, line+"\n"); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		send(`{"id":1,"method":"tools/call"}`)
		send(`{"id":2,"method":"tools/call"}`)
		send(`{"id":"queued","method":"tools/call"}`)
		send(`{"id":4,"method":"tools/call"}`)
		send(`{"method":"notifications/cancelled","params":{"requestId":4}}`)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		got := out.String()
		close(tr.release)
		w.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if strings.Count(got, `"id":"queued"`) != 1 || !strings.Contains(got, "超时") || strings.Count(got, "\n") != 1 {
			t.Fatalf("queue replies: %s", got)
		}
	})
}
