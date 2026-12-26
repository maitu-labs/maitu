package store

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// marketCodes 返回 n 只沪深 A 股代码（各段都算进市场广度）。
func marketCodes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%03d", []string{"600", "601", "603", "000", "002", "300"}[i/1000], i%1000)
	}
	return out
}

func seedMarketList(t *testing.T, s *Store, codes []string) {
	t.Helper()
	list := []ds.Stock{{Code: "510300", Kind: ds.KindFund}}
	for _, c := range codes {
		list = append(list, ds.Stock{Code: c, Kind: ds.KindStock})
	}
	if err := s.UpsertStockList(context.Background(), list, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// saveMarketDays 给 codes 写入 days 的日线与成交，走同步和看 K 线共用的写入口。
func saveMarketDays(t *testing.T, s *Store, codes []string, days ...string) {
	t.Helper()
	bars, ext := map[string][]ds.StockBar{}, map[string][]ds.StockExt{}
	for _, c := range codes {
		for i, d := range days {
			bars[c] = append(bars[c], ds.StockBar{Date: d, Close: 10 + float64(i), Mult: 1})
			ext[c] = append(ext[c], ds.StockExt{Date: d, Open: 10, High: 12, Low: 9, Volume: 100, Amount: 1000})
		}
	}
	if err := s.SaveStockBatch(context.Background(), map[string]map[string][]ds.StockBar{"t": bars}, ext); err != nil {
		t.Fatal(err)
	}
}

// 全市场日线够数的最近一个交易日：只看每只证券的最后日期。2026-12-24 是周四。
func TestFullMarketDay(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	codes := marketCodes(5200)
	seedMarketList(t, s, codes)
	type group struct {
		n   int
		day int
	}
	// 完整同步的一天：40 只停牌，最后日期分散在近五周；234 只早已退市，还留在清单里。
	leftovers := []group{{4926, 20261224}}
	for i := range 40 {
		d, _ := strconv.Atoi(time.Date(2026, 12, 23-i*35/40, 0, 0, 0, 0, time.UTC).Format("20060102"))
		leftovers = append(leftovers, group{1, d})
	}
	leftovers = append(leftovers, group{234, 20250601})
	for _, c := range []struct {
		name   string
		groups []group
		want   int
	}{
		{"还没有日线", nil, 0},
		{"历史没补齐时不判断", []group{{3999, 20261224}}, 0},
		{"刚过下限，有几只停牌", []group{{3990, 20261224}, {10, 20261110}}, 20261224},
		{"全部到当天", []group{{5200, 20261224}}, 20261224},
		{"只有一只有当天", []group{{1, 20261224}, {5199, 20261223}}, 20261223},
		{"同步到一半", []group{{3000, 20261224}, {2200, 20261223}}, 20261223},
		{"差一只到 95%", []group{{4939, 20261224}, {261, 20261223}}, 20261223},
		{"正好 95%", []group{{4940, 20261224}, {260, 20261223}}, 20261224},
		{"几天没开机后只看过一只", []group{{1, 20261224}, {5199, 20261217}}, 20261217},
		{"隔了几天才同步，做到八成多", []group{{4300, 20261224}, {900, 20261217}}, 20261217},
		{"跨周末", []group{{4500, 20261221}, {700, 20261218}}, 20261218},
		{"停牌和退市残留不到 5%", []group{{5000, 20261224}, {200, 20250601}}, 20261224},
		{"同步完整，停牌加退市残留超过 5%", leftovers, 20261224},
		{"有退市残留，同步到九成多", []group{{4600, 20261224}, {366, 20261223}, {234, 20250601}}, 20261223},
		{"超过 5% 一直取不到：不停在很久以前", []group{{4800, 20261224}, {400, 20250601}}, 20261224},
		{"超过 5% 一直取不到，当天只有几只", []group{{3, 20261224}, {4797, 20261223}, {400, 20250601}}, 20261223},
	} {
		if _, err := s.db.Exec(`UPDATE stock_list SET last_date=NULL`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE stock_list SET last_date=20261224 WHERE kind='fund'`); err != nil { // 基金不算
			t.Fatal(err)
		}
		from := 0
		for _, g := range c.groups {
			// 按代码升序取一段
			if _, err := s.db.Exec(`UPDATE stock_list SET last_date=? WHERE code IN (SELECT code FROM stock_list WHERE kind='stock' ORDER BY code LIMIT ? OFFSET ?)`, g.day, g.n, from); err != nil {
				t.Fatal(err)
			}
			from += g.n
		}
		if got, err := s.fullMarketDay(ctx); err != nil || got != c.want {
			t.Errorf("%s：得到 %d %v，应为 %d", c.name, got, err, c.want)
		}
	}
}

// 收盘后、同步做完前有人看过一只股票的 K 线：各处全市场统计仍按上一交易日，同步够数了再切过去。
func TestPartialDayKeepsPreviousMarketDay(t *testing.T) {
	const before, prev, today = "2026-12-22", "2026-12-23", "2026-12-24"
	s, ctx := openTemp(t), context.Background()
	codes := marketCodes(4100)
	seedMarketList(t, s, codes)
	saveMarketDays(t, s, append([]string{"510300"}, codes...), before, prev)

	check := func(step, want string, stocks int) {
		t.Helper()
		b, err := s.MarketBreadthDetail(ctx, today)
		if err != nil || b.AsOf != want || b.StockCount != stocks || b.ComparedCount != stocks || !b.Sufficient {
			t.Errorf("%s 市场广度：%s %d %d %v %q %v，应为 %s %d", step, b.AsOf, b.StockCount, b.ComparedCount, b.Sufficient, b.Reason, err, want, stocks)
		}
		rows, asOf, err := s.BuildScreenerSnapshot(ctx)
		fresh := 0
		for _, r := range rows {
			if r.Kind == ds.KindStock && r.Date == want {
				fresh++
			}
		}
		if err != nil || asOf != want || fresh != stocks {
			t.Errorf("%s 选股快照：%s %d %v，应为 %s %d", step, asOf, fresh, err, want, stocks)
		}
		if _, asOf, err := s.BuildScreenerSnapshotAt(ctx, today); err != nil || asOf != want {
			t.Errorf("%s 指定当天的截面：%s %v，应为 %s", step, asOf, err, want)
		}
		for _, to := range []string{"", today} {
			q, err := s.factorResearchQuery(ctx, "", to)
			if err != nil || q.asOf != want || q.to != want {
				t.Errorf("%s 因子研究 to=%q：asOf %s to %s %v，应为 %s", step, to, q.asOf, q.to, err, want)
			}
		}
		if st, err := s.StockStats(ctx); err != nil || st.Last != want {
			t.Errorf("%s 日线概况：%s %v，应为 %s", step, st.Last, err, want)
		}
		if d, err := s.StrategyDataDate(ctx); err != nil || d != want {
			t.Errorf("%s 策略数据日期：%s %v，应为 %s", step, d, err, want)
		}
		if d, err := s.KindLastDate(ctx, ds.KindStock); err != nil || d != want {
			t.Errorf("%s 质量报告：%s %v，应为 %s", step, d, err, want)
		}
		if c, err := s.FreshStockCoverage(ctx, today); err != nil || c.Latest != want {
			t.Errorf("%s 数据健康：%s %v，应为 %s", step, c.Latest, err, want)
		}
		if d, _, _, err := s.ZeroVolumeStockDays(ctx, 5); err != nil || d != want {
			t.Errorf("%s 成交量检查：%s %v，应为 %s", step, d, err, want)
		}
	}
	check("同步前", prev, 4100)
	saveMarketDays(t, s, []string{"000001"}, before, prev, today)
	check("看过一只", prev, 4100)
	saveMarketDays(t, s, []string{"510300"}, before, prev, today)
	b, err := s.MarketBreadthDetail(ctx, today)
	if err != nil || b.Themes[0].Code != "510300" || b.Themes[0].Date != today {
		t.Errorf("主题 ETF 仍取自己的最新一天：%+v %v", b.Themes[0], err)
	}
	saveMarketDays(t, s, codes[:2500], before, prev, today)
	check("同步到一半", prev, 4100)
	saveMarketDays(t, s, codes[:4080], before, prev, today) // 20 只停牌
	check("同步做完", today, 4080)
}

// 刚新装、历史没补齐：照旧取最大日期，样本不足照旧说明。
func TestPartialDayUnchangedWhileFilling(t *testing.T) {
	const prev, today = "2026-12-23", "2026-12-24"
	s, ctx := openTemp(t), context.Background()
	codes := marketCodes(5200)
	seedMarketList(t, s, codes)
	saveMarketDays(t, s, codes[:50], prev)
	saveMarketDays(t, s, codes[:2], prev, today)
	b, err := s.MarketBreadthDetail(ctx, today)
	if err != nil || b.AsOf != today || b.StockCount != 2 || b.Sufficient {
		t.Errorf("市场广度：%+v %v", b, err)
	}
	if _, asOf, err := s.BuildScreenerSnapshot(ctx); err != nil || asOf != today {
		t.Errorf("选股快照：%s %v", asOf, err)
	}
	if d, err := s.FullMarketDay(ctx); err != nil || d != "" {
		t.Errorf("还没补齐：%q %v", d, err)
	}
}

// 用户自己导入的北交所日线不会每天更新：不能拖住全市场的截止日，也不能让数据健康一直报日线不全。
func TestImportedBeijingSharesDoNotHoldBackMarketDay(t *testing.T) {
	const prev, today = 20261223, 20261224
	s, ctx := openTemp(t), context.Background()
	codes := marketCodes(4100)
	bse := []string{"430047", "830799", "870199"}
	for i := range 357 {
		bse = append(bse, fmt.Sprintf("920%03d", i))
	}
	seedMarketList(t, s, append(append([]string{}, codes...), bse...))
	if _, err := s.db.ExecContext(ctx, `UPDATE stock_list SET last_date=CASE WHEN substr(code,1,2) IN ('92','43','83','87') THEN ? ELSE ? END`, prev, today); err != nil {
		t.Fatal(err)
	}
	if day, err := s.fullMarketDay(ctx); err != nil || day != today {
		t.Fatalf("截止日 %d %v，应为 %d", day, err, today)
	}
	if c, err := s.FreshStockCoverage(ctx, "2026-12-24"); err != nil || c.Total != 4100 || c.Current != 4100 {
		t.Fatalf("覆盖率 %+v %v", c, err)
	}
}
