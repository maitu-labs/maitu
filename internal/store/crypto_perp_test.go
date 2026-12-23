package store

import (
	"context"
	"path/filepath"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func openPerpStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// X2：crypto_funding/crypto_oi 随 duckSchema 幂等建表，重复 Open 不报错、数据保留。
func TestCryptoPerpTablesIdempotent(t *testing.T) {
	ctx := context.Background()
	metaPath := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: 1000, Rate: 0.0001}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: 1000, OIUSD: 5000}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(metaPath)
	if err != nil {
		t.Fatalf("第二次 Open 应幂等：%v", err)
	}
	defer st.Close()
	rates, err := st.FundingRates(ctx, "okx", "BTCUSDT", 0, 0)
	if err != nil || len(rates) != 1 || rates[0].Rate != 0.0001 {
		t.Fatalf("rates=%+v err=%v", rates, err)
	}
	obs, err := st.OpenInterests(ctx, "okx", "BTCUSDT", "1H", 0, 0)
	if err != nil || len(obs) != 1 || obs[0].OIUSD != 5000 || obs[0].OI != nil {
		t.Fatalf("obs=%+v err=%v", obs, err)
	}
}

// X2：永续 K 线写入 market='perp'，现货兼容读取（Klines/KlinesBeforeWithSource/KlineLast）不受影响。
func TestPerpBarsDoNotAffectSpotReads(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	st.SetCryptoSourceOrder([]string{"okx", "binance"})
	st.SetCryptoPerpSourceOrder([]string{"okx"})
	spot := []ds.Kline{{T: 1000, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100}}
	if err := st.SaveKlines(ctx, "BTCUSDT", "1d", "okx", spot); err != nil {
		t.Fatal(err)
	}
	perp := []ds.Kline{
		{T: 1000, Open: 9, High: 10, Low: 8, Close: 9.9, Volume: 20, Quote: 200},
		{T: 2000, Open: 9.9, High: 11, Low: 9, Close: 10.9, Volume: 30, Quote: 300},
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1d", perp); err != nil {
		t.Fatal(err)
	}
	ks, err := st.Klines(ctx, "BTCUSDT", "1d", 0, 0)
	if err != nil || len(ks) != 1 || ks[0].Close != 1.5 {
		t.Fatalf("现货 Klines 被永续污染：%+v err=%v", ks, err)
	}
	ks, src, err := st.KlinesBeforeWithSource(ctx, "BTCUSDT", "1d", 0, 10)
	if err != nil || len(ks) != 1 || ks[0].Close != 1.5 || src != "okx" {
		t.Fatalf("现货 KlinesBeforeWithSource 被永续污染：%+v src=%s err=%v", ks, src, err)
	}
	if last, err := st.KlineLast(ctx, "BTCUSDT", "1d"); err != nil || last != 1000 {
		t.Fatalf("现货 KlineLast=%d err=%v", last, err)
	}
	ks, err = st.CryptoBars(ctx, "okx", "perp", "BTCUSDT", "1d", 0, 0)
	if err != nil || len(ks) != 2 || ks[0].Close != 9.9 {
		t.Fatalf("perp CryptoBars=%+v err=%v", ks, err)
	}
	ks, src, err = st.KlinesBeforeMarketWithSource(ctx, "perp", "BTCUSDT", "1d", 0, 10)
	if err != nil || len(ks) != 2 || src != "okx" {
		t.Fatalf("perp KlinesBeforeMarketWithSource=%+v src=%s err=%v", ks, src, err)
	}
	if last, err := st.KlineLastMarket(ctx, "perp", "BTCUSDT", "1d"); err != nil || last != 2000 {
		t.Fatalf("perp KlineLastMarket=%d err=%v", last, err)
	}
	if first, err := st.KlineFirstForVenue(ctx, "okx", "perp", "BTCUSDT", "1d"); err != nil || first != 1000 {
		t.Fatalf("KlineFirstForVenue=%d err=%v", first, err)
	}
}

// X2：资金费率按 (venue,symbol,t) 覆盖更新，读取升序、venue 过滤、[from,to) 窗口。
func TestFundingRateStorage(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	rates := []ds.FundingRate{{T: 3000, Rate: 0.0003}, {T: 1000, Rate: 0.0001}, {T: 2000, Rate: 0.0002}, {T: 1000, Rate: 0.0009}}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", rates); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundingRates(ctx, "binance", "BTCUSDT", []ds.FundingRate{{T: 1000, Rate: 0.0005}}); err != nil {
		t.Fatal(err)
	}
	pts, err := st.FundingRates(ctx, "", "BTCUSDT", 0, 0)
	if err != nil || len(pts) != 4 || pts[0].T != 1000 || pts[3].T != 3000 {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	pts, err = st.FundingRates(ctx, "okx", "BTCUSDT", 1500, 3000)
	if err != nil || len(pts) != 1 || pts[0].T != 2000 || pts[0].Venue != "okx" {
		t.Fatalf("窗口过滤 pts=%+v err=%v", pts, err)
	}
	if last, err := st.LastFundingRateT(ctx, "okx", "BTCUSDT"); err != nil || last != 3000 {
		t.Fatalf("LastFundingRateT=%d err=%v", last, err)
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: 1000, Rate: 0.001}}); err != nil {
		t.Fatal(err)
	}
	pts, err = st.FundingRates(ctx, "okx", "BTCUSDT", 0, 1500)
	if err != nil || len(pts) != 1 || pts[0].Rate != 0.001 {
		t.Fatalf("覆盖更新 pts=%+v err=%v", pts, err)
	}
}

// X2：持仓量按 (venue,symbol,period,t) 覆盖更新，period 与 venue 过滤。
func TestOpenInterestStorage(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	oi100, oi110, oi105 := 100.0, 110.0, 105.0
	obs := []ds.OpenInterest{{T: 1000, OI: &oi100, OIUSD: 5000}, {T: 2000, OI: &oi110, OIUSD: 5500}}
	if err := st.SaveOpenInterest(ctx, "binance", "BTCUSDT", "1H", obs); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: 1000, OIUSD: 2900}}); err != nil {
		t.Fatal(err)
	}
	pts, err := st.OpenInterests(ctx, "", "BTCUSDT", "", 0, 0)
	if err != nil || len(pts) != 3 {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	pts, err = st.OpenInterests(ctx, "binance", "BTCUSDT", "1H", 0, 0)
	if err != nil || len(pts) != 2 || pts[0].OI == nil || *pts[0].OI != 100 || pts[0].OIUSD != 5000 || pts[0].Period != "1H" {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	pts, err = st.OpenInterests(ctx, "", "BTCUSDT", "1D", 0, 0)
	if err != nil || len(pts) != 0 {
		t.Fatalf("period 过滤 pts=%+v err=%v", pts, err)
	}
	if last, err := st.LastOpenInterestT(ctx, "binance", "BTCUSDT", "1H"); err != nil || last != 2000 {
		t.Fatalf("LastOpenInterestT=%d err=%v", last, err)
	}
	if err := st.SaveOpenInterest(ctx, "binance", "BTCUSDT", "1H", []ds.OpenInterest{{T: 1000, OI: &oi105, OIUSD: 5200}}); err != nil {
		t.Fatal(err)
	}
	pts, err = st.OpenInterests(ctx, "binance", "BTCUSDT", "1H", 0, 1500)
	if err != nil || len(pts) != 1 || pts[0].OI == nil || *pts[0].OI != 105 || pts[0].OIUSD != 5200 {
		t.Fatalf("覆盖更新 pts=%+v err=%v", pts, err)
	}
}

// RN2：旧库 crypto_oi.oi NOT NULL 幂等迁移为可空；NULL OI 可写入，旧行保留。
func TestCryptoOINullableMigration(t *testing.T) {
	ctx := context.Background()
	metaPath := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟旧库：重建 NOT NULL 约束并写入一条 oi=0 的历史数据。
	for _, q := range []string{
		`DROP TABLE crypto_oi`,
		`CREATE TABLE crypto_oi (venue TEXT NOT NULL, symbol TEXT NOT NULL, period TEXT NOT NULL, t BIGINT NOT NULL, oi DOUBLE NOT NULL, oi_usd DOUBLE NOT NULL, PRIMARY KEY (venue, symbol, period, t))`,
		`INSERT INTO crypto_oi VALUES ('okx','BTCUSDT','1H',1000,0,5000)`,
	} {
		if _, err := st.duck.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	st, err = Open(metaPath)
	if err != nil {
		t.Fatalf("迁移后 Open 应成功：%v", err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: 2000, OIUSD: 6000}}); err != nil {
		t.Fatalf("迁移后应可写入 NULL OI：%v", err)
	}
	pts, err := st.OpenInterests(ctx, "okx", "BTCUSDT", "1H", 0, 0)
	if err != nil || len(pts) != 2 || pts[0].OIUSD != 5000 || pts[1].OI != nil || pts[1].OIUSD != 6000 {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	st.Close()
	st, err = Open(metaPath)
	if err != nil {
		t.Fatalf("重复迁移应幂等：%v", err)
	}
	st.Close()
}

// RN4：perp-reset 只清永续数据，现货行不受影响；预览只读不删除。
func TestResetPerpKeepsSpot(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	bar := []ds.Kline{{T: 1000, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100}}
	if err := st.SaveKlines(ctx, "BTCUSDT", "1h", "okx", bar); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", bar); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "binance", "perp", "BTCUSDT", "1h", bar); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: 1000, Rate: 0.0001}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: 1000, OIUSD: 5000}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLongShort(ctx, "okx", "BTCUSDT", "1H", []ds.LongShort{{T: 1000, Ratio: 3.9}}); err != nil {
		t.Fatal(err)
	}
	c, err := st.PerpCounts(ctx)
	if err != nil || c.Bars != 2 || c.Funding != 1 || c.OI != 1 || c.LSR != 1 {
		t.Fatalf("预览 counts=%+v err=%v", c, err)
	}
	if again, err := st.PerpCounts(ctx); err != nil || again != c {
		t.Fatalf("预览应只读不删除：%+v err=%v", again, err)
	}
	got, err := st.ResetPerp(ctx)
	if err != nil || got != c {
		t.Fatalf("删除 counts=%+v err=%v", got, err)
	}
	ks, err := st.Klines(ctx, "BTCUSDT", "1h", 0, 0)
	if err != nil || len(ks) != 1 || ks[0].Close != 1.5 {
		t.Fatalf("现货行必须原样保留：ks=%+v err=%v", ks, err)
	}
	if c, err := st.PerpCounts(ctx); err != nil || c != (PerpResetCounts{}) {
		t.Fatalf("永续应已清空：%+v err=%v", c, err)
	}
}
