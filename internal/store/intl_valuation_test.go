package store

import (
	"context"
	"path/filepath"
	"testing"
)

// v8-G2：intl_valuation 随 duckSchema 幂等建表（CI 在 CGO=0 的 SQLite 回退与 CGO=1 的 DuckDB 下都跑）；
// 缺的字段存 NULL，不用 0 冒充；同一天重复写覆盖；不合法的代码、日期和四项全缺的行跳过。
func TestIntlValuationUpsertAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "val.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f := func(v float64) *float64 { return &v }
	n, err := st.UpsertIntlValuations(ctx, "US", []IntlValuation{
		{Symbol: "AAPL", Date: "2026-12-17", MarketCap: f(3.9e12), PeTTM: f(37.6), PB: f(52.1), DividendYield: f(0.33), Source: "tencent"},
		{Symbol: "QQQ", Date: "2026-12-17", MarketCap: f(3.1e11), PeTTM: f(0), PB: f(-1), DividendYield: f(0), Source: "tencent"},
		{Symbol: "LOSS", Date: "2026-12-17", PeTTM: f(-8), Source: "tencent"},
		{Symbol: "SPX", Date: "2026-12-17", Source: "tencent"},                     // 四项全缺
		{Symbol: "600519", Date: "2026-12-17", MarketCap: f(1), Source: "tencent"}, // A 股代码
		{Symbol: "MSFT", Date: "12/17/2026", MarketCap: f(1), Source: "tencent"},   // 日期不合法
	})
	if err != nil || n != 3 {
		t.Fatalf("写入：%d %v", n, err)
	}
	// 同一天重复写覆盖，不新增行
	if _, err := st.UpsertIntlValuations(ctx, "US", []IntlValuation{{Symbol: "AAPL", Date: "2026-12-17", MarketCap: f(4e12), Source: "tencent"},
		{Symbol: "AAPL", Date: "2026-12-18", MarketCap: f(4.1e12), PeTTM: f(38), Source: "tencent"}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = Open(path) // 重复 Open：建表幂等、数据保留
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.IntlValuations(ctx, "US", "AAPL", "", "")
	if err != nil || len(rows) != 2 {
		t.Fatalf("AAPL：%+v %v", rows, err)
	}
	if r := rows[0]; r.Date != "2026-12-17" || *r.MarketCap != 4e12 || r.PeTTM != nil || r.DividendYield != nil {
		t.Fatalf("同一天覆盖为最后一次写入：%+v", r)
	}
	if rows, _ = st.IntlValuations(ctx, "US", "AAPL", "2026-12-18", ""); len(rows) != 1 || *rows[0].PeTTM != 38 {
		t.Fatalf("按日期区间读：%+v", rows)
	}
	rows, _ = st.IntlValuations(ctx, "US", "QQQ", "", "")
	if len(rows) != 1 || rows[0].PeTTM != nil || rows[0].PB != nil || rows[0].DividendYield != nil || *rows[0].MarketCap != 3.1e11 {
		t.Fatalf("0 与负数存 NULL：%+v", rows)
	}
	rows, _ = st.IntlValuations(ctx, "US", "LOSS", "", "")
	if len(rows) != 1 || *rows[0].PeTTM != -8 {
		t.Fatalf("负 PE 照存：%+v", rows)
	}
	for _, sym := range []string{"SPX", "600519", "MSFT"} {
		if rows, _ = st.IntlValuations(ctx, "US", sym, "", ""); len(rows) != 0 {
			t.Fatalf("%s 不该写入：%+v", sym, rows)
		}
	}
}
