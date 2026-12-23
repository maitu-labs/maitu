package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

func TestMinuteDayCacheRoundTripAndCap(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "md.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	if got, err := st.MinuteDayCached(ctx, "cn", "stock:600519", "2026-11-20", now); err != nil || got != nil {
		t.Fatalf("miss: %v %v", got, err)
	}
	body := []byte(`{"market":"cn","code":"600519","points":[1,2,3]}`)
	if err := st.SaveMinuteDay(ctx, "cn", "stock:600519", "2026-11-20", body, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.MinuteDayCached(ctx, "cn", "stock:600519", "2026-11-20", now)
	if err != nil || string(got) != string(body) {
		t.Fatalf("hit: %s %v", got, err)
	}
	// 同一键覆盖写，不重复
	if err := st.SaveMinuteDay(ctx, "cn", "stock:600519", "2026-11-20", []byte(`{"v":2}`), now); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.MinuteDayCacheRows(ctx); n != 1 {
		t.Fatalf("rows=%d", n)
	}

	// 超过容量时只淘汰同一市场里最久没看的（加密行大，单独上限，不挤掉 A 股）
	for i := range 5 {
		if err := st.saveMinuteDay(ctx, "crypto", "binance:BTCUSDT", fmt.Sprintf("2026-11-%02d", i+1), []byte(`{}`), now.Add(time.Duration(i+1)*time.Hour), 4); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := st.MinuteDayCacheRows(ctx); n != 5 {
		t.Fatalf("crypto capped at 4 plus the A-share row: rows=%d", n)
	}
	if got, _ := st.MinuteDayCached(ctx, "crypto", "binance:BTCUSDT", "2026-11-01", now); got != nil {
		t.Fatal("the least recently used crypto row should be evicted first")
	}
	if got, _ := st.MinuteDayCached(ctx, "cn", "stock:600519", "2026-11-20", now); got == nil {
		t.Fatal("another market must not be evicted by crypto writes")
	}
	if got, _ := st.MinuteDayCached(ctx, "crypto", "binance:BTCUSDT", "2026-11-05", now); got == nil {
		t.Fatal("the newest row must stay")
	}
	if minuteDayCap("crypto") >= minuteDayCap("cn") || minuteDayCap("hk") != minuteDayCap("cn") {
		t.Fatalf("caps: crypto %d cn %d other %d", minuteDayCap("crypto"), minuteDayCap("cn"), minuteDayCap("hk"))
	}
}
