package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func TestAppConfigRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cfg.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, _, _, ok, err := st.LoadAppConfig(ctx)
	if err != nil || ok {
		t.Fatalf("expected empty config initially, ok=%v err=%v", ok, err)
	}

	def := config.Default()
	def.Listen = "127.0.0.1:9999"
	def.Polymarket.Strategy.DF = 7
	def.Polymarket.Book.WS = true
	now := time.Now()
	if err := st.SaveAppConfig(ctx, def, "db", now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAdminPasswordHash(ctx, "$2a$10$dummyhash", now); err != nil {
		t.Fatal(err)
	}

	got, src, updatedAt, ok, err := st.LoadAppConfig(ctx)
	if err != nil || !ok {
		t.Fatalf("load config failed: ok=%v err=%v", ok, err)
	}
	if src != "db" || updatedAt == "" {
		t.Fatalf("unexpected meta: src=%q updatedAt=%q", src, updatedAt)
	}
	if got.Listen != "127.0.0.1:9999" || got.Polymarket.Strategy.DF != 7 || !got.Polymarket.Book.WS {
		t.Fatalf("mismatch config: %+v", got)
	}
	if got.AdminPasswordHash != "$2a$10$dummyhash" {
		t.Fatalf("expected password hash restored, got %q", got.AdminPasswordHash)
	}
}

// P9-A3：Stocks.Options 中的数值经 app_config JSON 往返后变为 float64，OptInt 必须仍能读出。
func TestAppConfigStockOptionNumbersRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cfg.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.Stocks.Options = map[string]map[string]any{"tdx": {"connections": 8}, "tencent": {"interval_ms": 1500}}
	if err := st.SaveAppConfig(ctx, cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, ok, err := st.LoadAppConfig(ctx)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if n, ok := ds.OptInt(loaded.Stocks.Options["tdx"]["connections"]); !ok || n != 8 {
		t.Fatalf("connections = %v (%T)", loaded.Stocks.Options["tdx"]["connections"], loaded.Stocks.Options["tdx"]["connections"])
	}
	if n, ok := ds.OptInt(loaded.Stocks.Options["tencent"]["interval_ms"]); !ok || n != 1500 {
		t.Fatalf("interval_ms = %v", loaded.Stocks.Options["tencent"]["interval_ms"])
	}
}
