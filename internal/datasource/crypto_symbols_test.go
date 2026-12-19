package datasource

import "testing"

func TestSyncableCryptoSymbol(t *testing.T) {
	for _, c := range []struct {
		base, quote, want string
	}{
		{"BTC", "USDT", "BTCUSDT"}, {"doge", "usdt", "DOGEUSDT"}, {"ETH", "BTC", "ETHBTC"}, {"SOL", "USDC", "SOLUSDC"},
		{"BTC", "EUR", ""}, {"BTC", "TRY", ""}, {"", "USDT", ""}, {"1000-SATS", "USDT", ""},
		// 基础币本身像计价币时，按后缀顺序仍能拆回原样。
		{"XUSD", "USDT", "XUSDUSDT"}, {"USDC", "USDT", "USDCUSDT"},
	} {
		got, ok := SyncableCryptoSymbol(c.base, c.quote)
		if (c.want == "") == ok || (ok && got.Symbol != c.want) {
			t.Errorf("%s/%s → %+v %v, want %q", c.base, c.quote, got, ok, c.want)
		}
	}
	if _, ok := SyncableCryptoSymbol("AUSD", "C"); ok {
		t.Error("unsupported quote must be rejected")
	}
	if b, q, ok := SplitCryptoSymbol("DOGEUSDT"); !ok || b != "DOGE" || q != "USDT" {
		t.Errorf("split %s %s %v", b, q, ok)
	}
	if v := OptionalPositive(" 1.5 "); v == nil || *v != 1.5 {
		t.Errorf("OptionalPositive %v", v)
	}
	for _, raw := range []string{"", "0", "-1", "NaN", "abc"} {
		if OptionalPositive(raw) != nil {
			t.Errorf("OptionalPositive(%q) must be nil", raw)
		}
	}
}
