package store

import (
	"context"
	"path/filepath"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func TestCryptoBarVenueMarketMigrationIsIdempotent(t *testing.T) {
	ctx := context.Background()
	metaPath := filepath.Join(t.TempDir(), "mt.db")
	duckPath := DefaultDuckPath(metaPath)
	duck, err := openAnalyticalDB(duckPath, marketDB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = duck.ExecContext(ctx, `CREATE TABLE analytical_migration(name VARCHAR PRIMARY KEY);
CREATE TABLE crypto_bar(symbol TEXT NOT NULL, interval TEXT NOT NULL, t BIGINT NOT NULL,
open DOUBLE NOT NULL, high DOUBLE NOT NULL, low DOUBLE NOT NULL, close DOUBLE NOT NULL,
volume DOUBLE NOT NULL, quote DOUBLE NOT NULL, source TEXT NOT NULL,
PRIMARY KEY(symbol, interval, t));`)
	if err != nil {
		duck.Close()
		t.Fatal(err)
	}
	for i := int64(0); i < 50; i++ {
		_, err = duck.ExecContext(ctx, `INSERT INTO crypto_bar VALUES (?,?,?,?,?,?,?,?,?,?)`, "BTCUSDT", "1d", i, float64(1+i), float64(2+i), float64(i), 1.5+float64(i), float64(10+i), float64(20+i), "legacy")
		if err != nil {
			duck.Close()
			t.Fatal(err)
		}
	}
	duck.Close()

	st, err := Open(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.CryptoBars(ctx, "legacy", "spot", "BTCUSDT", "1d", 0, 0)
	if err != nil || len(got) != 50 {
		t.Fatalf("migrated bars=%d err=%v", len(got), err)
	}
	if got[0].T != 0 || got[0].Close != 1.5 || got[49].T != 49 || got[49].Close != 50.5 {
		t.Fatalf("migration changed bars: first=%+v last=%+v", got[0], got[49])
	}
	st.Close()

	st, err = Open(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err = st.CryptoBars(ctx, "legacy", "spot", "BTCUSDT", "1d", 0, 0)
	if err != nil || len(got) != 50 {
		t.Fatalf("second migration bars=%d err=%v", len(got), err)
	}
}

func TestCryptoBarsKeepSourcesAndPreferredFallback(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SetCryptoSourceOrder([]string{"binance", "okx"})
	bar := ds.Kline{T: 1000, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 3, Quote: 4}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1d", []ds.Kline{bar}); err != nil {
		t.Fatal(err)
	}
	got, source, err := st.CryptoBarsPreferred(ctx, nil, "spot", "BTCUSDT", "1d", 0, 0)
	if err != nil || source != "okx" || len(got) != 1 {
		t.Fatalf("fallback bars=%d source=%q err=%v", len(got), source, err)
	}
	bar.Close = 2.5
	if err := st.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1d", []ds.Kline{bar}); err != nil {
		t.Fatal(err)
	}
	got, source, err = st.CryptoBarsPreferred(ctx, nil, "spot", "BTCUSDT", "1d", 0, 0)
	if err != nil || source != "binance" || len(got) != 1 || got[0].Close != 2.5 {
		t.Fatalf("preferred bars=%d source=%q close=%v err=%v", len(got), source, got[0].Close, err)
	}
	var count int
	if err := st.duck.QueryRowContext(ctx, `SELECT COUNT(*) FROM crypto_bar WHERE symbol='BTCUSDT' AND interval='1d' AND t=1000`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("sources overwritten each other, rows=%d", count)
	}
}

func TestCompatibleCryptoReadsMergeVenuesByTimestamp(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SetCryptoSourceOrder([]string{"binance", "okx"})
	binance := []ds.Kline{
		{T: 1, Open: 10, High: 11, Low: 9, Close: 10, Volume: 1},
		{T: 2, Open: 20, High: 21, Low: 19, Close: 20, Volume: 2},
		{T: 3, Open: 30, High: 31, Low: 29, Close: 30, Volume: 3},
	}
	okx := []ds.Kline{
		{T: 3, Open: 300, High: 301, Low: 299, Close: 300, Volume: 30},
		{T: 4, Open: 40, High: 41, Low: 39, Close: 40, Volume: 4},
		{T: 5, Open: 50, High: 51, Low: 49, Close: 50, Volume: 5},
	}
	if err := st.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1d", binance); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1d", okx); err != nil {
		t.Fatal(err)
	}

	got, err := st.Klines(ctx, "BTCUSDT", "1d", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0].T != 1 || got[3].T != 4 || got[4].T != 5 {
		t.Fatalf("merged timestamps=%v", got)
	}
	if got[2].Close != 30 {
		t.Fatalf("overlap did not use preferred venue: close=%v", got[2].Close)
	}

	before, source, err := st.KlinesBeforeWithSource(ctx, "BTCUSDT", "1d", 0, 3)
	if err != nil {
		t.Fatal(err)
	}
	if source != "okx" || len(before) != 3 || before[0].T != 3 || before[2].T != 5 {
		t.Fatalf("latest merged source=%q bars=%v", source, before)
	}
	last, err := st.KlineLast(ctx, "BTCUSDT", "1d")
	if err != nil || last != 5 {
		t.Fatalf("merged last=%d err=%v", last, err)
	}
}

// X3：单一交易所读取不回退、不补缺口；primary 把默认交易所移到读取首位。
func TestKlinesBeforeVenueAndPrimary(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	st.SetCryptoSourceOrder([]string{"binance", "okx"})
	const hour = int64(3600_000)
	const base = int64(1796328000000)
	okx := []ds.Kline{{T: base - 4*hour, Close: 1}, {T: base - 2*hour, Close: 3}}
	bin := []ds.Kline{{T: base - 3*hour, Close: 2}, {T: base - hour, Close: 4}}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", okx); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1h", bin); err != nil {
		t.Fatal(err)
	}
	// 单一 venue：只返回 okx 的 2 根，中间缺口不用 binance 补。
	ks, err := st.KlinesBeforeVenue(ctx, "okx", "spot", "BTCUSDT", "1h", 0, 10)
	if err != nil || len(ks) != 2 || ks[0].Close != 1 || ks[1].Close != 3 {
		t.Fatalf("单 venue ks=%+v err=%v", ks, err)
	}
	// 单一 venue 无数据：返回空，不回退其他交易所。
	if ks, err := st.KlinesBeforeVenue(ctx, "okx", "spot", "ETHUSDT", "1h", 0, 10); err != nil || len(ks) != 0 {
		t.Fatalf("无数据应返回空 ks=%+v err=%v", ks, err)
	}
	// 兼容读取按时间戳合并：4 根，最新一根来自 binance。
	ks, src, err := st.KlinesBeforeMarketWithSource(ctx, "spot", "BTCUSDT", "1h", 0, 10)
	if err != nil || len(ks) != 4 || src != "binance" {
		t.Fatalf("合并 ks=%d src=%s err=%v", len(ks), src, err)
	}
	// primary=okx：相同时间戳优先 okx。
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", []ds.Kline{{T: base - hour, Close: 9}}); err != nil {
		t.Fatal(err)
	}
	st.SetCryptoPrimary("okx")
	ks, src, err = st.KlinesBeforeMarketWithSource(ctx, "spot", "BTCUSDT", "1h", 0, 10)
	if err != nil || src != "okx" || ks[len(ks)-1].Close != 9 {
		t.Fatalf("primary=okx src=%s last=%+v err=%v", src, ks[len(ks)-1], err)
	}
	// primary 不影响单一 venue 读取。
	if ks, err := st.KlinesBeforeVenue(ctx, "binance", "spot", "BTCUSDT", "1h", 0, 10); err != nil || len(ks) != 2 || ks[1].Close != 4 {
		t.Fatalf("单 venue binance ks=%+v err=%v", ks, err)
	}
}
