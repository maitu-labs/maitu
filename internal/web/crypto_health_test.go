package web

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// 整点刚过时，上一小时的 K 线要等下一轮同步（默认每 15 分钟）才取得到，这几分钟不算停更；过了还没有才报。
func TestCryptoHealthAllowsNextSyncRound(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	srv.opt.Crypto = job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7, "1d": 7}, 15*time.Minute)
	ctx := t.Context()
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ds.Shanghai)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// 本地最新：1h 是 00:00–01:00 那根，1d 是前一天 08:00 收盘那根。
	for iv, open := range map[string]string{"1h": "2026-12-25 00:00", "1d": "2026-12-23 08:00"} {
		k := ds.Kline{T: at(open).UnixMilli(), Open: 1, High: 1, Low: 1, Close: 1, Volume: 1, Quote: 1}
		if err := st.SaveKlinesMarket(ctx, perpTestSpotSource{}.Name(), "spot", "BTCUSDT", iv, []ds.Kline{k}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ now, want string }{
		{"2026-12-25 01:59", job.HealthOK},
		{"2026-12-25 02:05", job.HealthOK}, // 01:00–02:00 那根还没同步到
		{"2026-12-25 02:20", job.HealthOK},
		{"2026-12-25 02:21", job.HealthPartial}, // 过了一轮同步还没有：停更
		{"2026-12-25 08:21", job.HealthStale},   // 日线也停了
	} {
		d, ok := srv.cryptoHealth(ctx, at(c.now))
		if !ok || d.Status != c.want {
			t.Fatalf("%s: status %q, want %q (%s)", c.now, d.Status, c.want, d.Detail)
		}
	}
}

func TestCryptoFreshnessConcurrentClose(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	srv.opt.Crypto = job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 15*time.Minute)
	closed := time.Date(2026, 12, 25, 10, 0, 0, 0, ds.Shanghai)
	k := ds.Kline{T: closed.Add(-time.Hour).UnixMilli(), Open: 1, High: 1, Low: 1, Close: 1, Volume: 1, Quote: 1}
	if err := st.SaveKlinesMarket(t.Context(), perpTestSpotSource{}.Name(), "spot", "BTCUSDT", "1h", []ds.Kline{k}); err != nil {
		t.Fatal(err)
	}
	start := closed.Add(-time.Second)
	srv.now = func() time.Time { return closed.Add(time.Second) }
	if f, err := srv.cryptoFreshness(t.Context(), start); err != nil || f.Current != 1 {
		t.Fatalf("freshness=%+v err=%v", f, err)
	}
	srv.now = func() time.Time { return start }
	if f, err := srv.cryptoFreshness(t.Context(), start); err != nil || f.Current != 0 {
		t.Fatalf("future close accepted: %+v err=%v", f, err)
	}
}
