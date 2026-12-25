package store

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// ---- P9-A2 回归测试：跨年停牌误杀、后验收益偏差、送转后股息率 ----

func setStockLastDates(t *testing.T, st *Store, last map[string]int) {
	t.Helper()
	for code, d := range last {
		if _, err := st.db.Exec(`UPDATE stock_list SET last_date=? WHERE code=?`, d, code); err != nil {
			t.Fatal(err)
		}
	}
}

// insertDatedBars 按显式日期写入日线。
func insertDatedBars(t *testing.T, st *Store, code string, dates []int, closes, mults []float64) {
	t.Helper()
	rows := make([][]any, len(dates))
	for i := range dates {
		rows[i] = []any{code, dates[i], closes[i], mults[i], "test"}
	}
	tx, err := st.duck.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := bulkUpsert(context.Background(), tx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `, ` ON CONFLICT(code,d) DO NOTHING`, 5, rows, 400); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func dayRange(from string, n int) []int {
	start, _ := time.Parse(time.DateOnly, from)
	out := make([]int, n)
	for i := range out {
		out[i] = dateInt(start.AddDate(0, 0, i).Format(time.DateOnly))
	}
	return out
}

func constSeries(n int, v float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func findScreenerRow(rows []ScreenerRow, code string) *ScreenerRow {
	for i := range rows {
		if rows[i].Code == code {
			return &rows[i]
		}
	}
	return nil
}

func TestScreenerSuspensionUsesCalendarDays(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	upsertKinds(t, st, map[string]string{"600010": "stock", "600011": "stock", "600013": "stock", "600014": "stock"})
	// 600010 最后交易日 2024-12-31，截面 2025-01-02：仅停 1 个自然日，不应被误杀。
	d1 := dayRange("2024-06-01", 214) // 至 2024-12-31
	insertDatedBars(t, st, "600010", d1, constSeries(len(d1), 10), constSeries(len(d1), 1))
	d2 := dayRange("2024-06-01", 216) // 至 2025-01-02
	insertDatedBars(t, st, "600011", d2, constSeries(len(d2), 10), constSeries(len(d2), 1))
	// 600013 最后交易日 2024-11-25：距 2024-12-31 仅 36 天（旧逻辑 20241231-20241125=106 被误杀）。
	d3 := dayRange("2024-06-01", 178)
	insertDatedBars(t, st, "600013", d3, constSeries(len(d3), 10), constSeries(len(d3), 1))
	// 600014 最后交易日 2024-10-01：距 2025-01-02 共 93 天，应跳过。
	d4 := dayRange("2024-06-01", 123)
	insertDatedBars(t, st, "600014", d4, constSeries(len(d4), 10), constSeries(len(d4), 1))
	setStockLastDates(t, st, map[string]int{"600010": d1[len(d1)-1], "600011": d2[len(d2)-1], "600013": d3[len(d3)-1], "600014": d4[len(d4)-1]})

	rows, _, err := st.BuildScreenerSnapshotAt(ctx, "2025-01-02")
	if err != nil {
		t.Fatal(err)
	}
	if findScreenerRow(rows, "600010") == nil {
		t.Fatal("跨年仅停牌 1 天的 600010 被误杀")
	}
	if findScreenerRow(rows, "600014") != nil {
		t.Fatal("停牌 93 天的 600014 应被跳过")
	}
	rows, _, err = st.BuildScreenerSnapshotAt(ctx, "2024-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if findScreenerRow(rows, "600013") == nil {
		t.Fatal("停牌 36 天的 600013 不应被跳过")
	}
}

func TestScreenerDividendYieldAdjustsBonusShares(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	upsertKinds(t, st, map[string]string{"600012": "stock"})
	dates := dayRange("2024-01-01", 366) // 至 2024-12-31
	closes, mults := make([]float64, len(dates)), make([]float64, len(dates))
	for i, d := range dates {
		mults[i] = 1
		switch {
		case d < 20240603:
			closes[i] = 11
		case d < 20240701:
			closes[i] = 10
		default:
			closes[i] = 5
		}
		if d == 20240603 {
			mults[i] = 1.1 // 每股派 1 元：11 → 10
		}
		if d == 20240701 {
			mults[i] = 2 // 10 送 10
		}
	}
	insertDatedBars(t, st, "600012", dates, closes, mults)
	setStockLastDates(t, st, map[string]int{"600012": dates[len(dates)-1]})
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600012", ExDate: "2024-06-03", ReportDate: "2023-12-31", CashPerShare: 1}}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.BuildScreenerSnapshotAt(ctx, "2024-12-31")
	if err != nil {
		t.Fatal(err)
	}
	row := findScreenerRow(rows, "600012")
	if row == nil || row.DivYieldTTM == nil {
		t.Fatalf("缺少 600012 股息率: %+v", row)
	}
	if math.Abs(*row.DivYieldTTM-10) > 1e-9 {
		t.Fatalf("10 送 10 后股息率应为 10%%（0.5/5），实际 %v", *row.DivYieldTTM)
	}
}

func TestCorpActionsCashTTM(t *testing.T) {
	c := NewCorpActions()
	// 2024-03-01 派 0.5（20→19.5，mult=20/19.5）；2024-05-06 10 送 10 派 1（19.5→9.25，mult=19.5/9.25）。
	c.AddBar("A", "2024-03-01", 20/19.5, 20)
	c.AddBar("A", "2024-05-06", 19.5/9.25, 19.5)
	c.AddDividend("A", "2024-03-01", 0.5)
	c.AddDividend("A", "2024-05-06", 1)
	c.AddDividend("A", "2023-01-01", 9) // 超出 TTM 窗口
	got := c.CashTTM("A", "2024-12-31")
	want := 0.5/2 + 1.0/2
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("CashTTM = %v, want %v", got, want)
	}
	if got := c.CashTTM("A", "2024-04-01"); math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("送转前 CashTTM = %v, want 0.5", got)
	}
}

func TestScreenerForwardReturnsUseMarketCalendarAndKeepDelisted(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	all := dayRange("2024-01-01", 243) // 第 60 天为截面 2024-03-01
	asOf := intDate(all[60])
	// A：截面后价格 10 → 11，第 100 天 10 送 10（5.5，mult=2），复权收益恒为 +10%。
	ac, am := make([]float64, len(all)), constSeries(len(all), 1)
	for i := range all {
		switch {
		case i <= 60:
			ac[i] = 10
		case i < 100:
			ac[i] = 11
		default:
			ac[i] = 5.5
		}
	}
	am[100] = 2
	insertDatedBars(t, st, "600020", all, ac, am)
	// B：截面后跌到 8 并在第 70 天后退市（无后续日线），必须按最后价计入样本。
	bd := all[:71]
	bc := make([]float64, len(bd))
	for i := range bd {
		bc[i] = 10
		if i > 60 {
			bc[i] = 8
		}
	}
	insertDatedBars(t, st, "600021", bd, bc, constSeries(len(bd), 1))
	// C：第 51–74 天停牌，截面日无日线；复牌后 12 元。基准价应取截面日前最后收盘 10。
	var cd []int
	var cc []float64
	for i, d := range all {
		if i > 50 && i < 75 {
			continue
		}
		cd = append(cd, d)
		if i <= 50 {
			cc = append(cc, 10)
		} else {
			cc = append(cc, 12)
		}
	}
	insertDatedBars(t, st, "600022", cd, cc, constSeries(len(cd), 1))

	rows := []ScreenerRow{{Code: "600020"}, {Code: "600021"}, {Code: "600022"}}
	summary, err := st.FillScreenerForwardReturns(ctx, asOf, nil, rows)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"600020": 0.1, "600021": -0.2, "600022": 0.2}
	for _, r := range rows {
		for name, got := range map[string]*float64{"20": r.Ret20Fwd, "60": r.Ret60Fwd, "120": r.Ret120Fwd} {
			if got == nil || math.Abs(*got-want[r.Code]) > 1e-9 {
				t.Fatalf("%s 后验 %s 日收益 = %v, want %v", r.Code, name, got, want[r.Code])
			}
		}
	}
	for _, h := range summary.Horizons {
		if h.Sample != 3 {
			t.Fatalf("%d 日后验样本 = %d，退市股应计入样本", h.Days, h.Sample)
		}
	}
	// 截面给出的行带着最后一根日线的日期：只从那天读起，停牌股（最后一根在截面日之前）的结果也要一样。
	for code := range want {
		if err := st.UpsertStockList(ctx, []ds.Stock{{Code: code, Kind: ds.KindStock}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, _, err := st.BuildScreenerSnapshotAt(ctx, asOf)
	if err != nil {
		t.Fatal(err)
	}
	days, err := st.ScreenerForwardDays(ctx, asOf)
	if err != nil || len(days) != 120 {
		t.Fatalf("截面之后应有 120 个交易日：%d %v", len(days), err)
	}
	dated, suspended := []ScreenerRow{}, false
	for _, r := range snapshot {
		if want[r.Code] != 0 {
			dated, suspended = append(dated, r), suspended || r.Date < asOf
		}
	}
	again, err := st.FillScreenerForwardReturns(ctx, asOf, days, dated)
	if err != nil || len(dated) != 3 || !suspended || !reflect.DeepEqual(again, summary) {
		t.Fatalf("按最后日期读与全读不一致：%d 行、含停牌 %v、%+v / %+v %v", len(dated), suspended, again, summary, err)
	}
	for _, r := range dated {
		if r.Ret120Fwd == nil || math.Abs(*r.Ret120Fwd-want[r.Code]) > 1e-9 {
			t.Fatalf("%s 后验 120 日收益 = %v, want %v", r.Code, r.Ret120Fwd, want[r.Code])
		}
	}
	// 截面后交易日不足 120 天时，120 日后验应为空而非用个股自身稀疏日线拼凑。
	late := []ScreenerRow{{Code: "600020"}}
	if _, err := st.FillScreenerForwardReturns(ctx, intDate(all[200]), nil, late); err != nil {
		t.Fatal(err)
	}
	if late[0].Ret120Fwd != nil || late[0].Ret20Fwd == nil {
		t.Fatalf("截面后仅 42 个交易日：ret20=%v ret120=%v", late[0].Ret20Fwd, late[0].Ret120Fwd)
	}
}

func TestCorpActionsCashTTMCountsNextYearSamePayoutOnce(t *testing.T) {
	c := NewCorpActions()
	// 茅台式一年两次分红：除权日每年差一两天，12-18 时自然年窗口里会落进 2025-12-19、2026-06-26、2026-12-18 三笔。
	c.AddDividend("M", "2025-06-26", 27.673)
	c.AddDividend("M", "2025-12-19", 23.957)
	c.AddDividend("M", "2026-06-26", 28.02423)
	c.AddDividend("M", "2026-12-18", 25.6)
	if got, want := c.CashTTM("M", "2026-12-18"), 28.02423+25.6; math.Abs(got-want) > 1e-9 {
		t.Fatalf("2025-12-19 已被下一年同期取代：CashTTM = %v, want %v", got, want)
	}
	if got, want := c.CashTTM("M", "2026-12-17"), 23.957+28.02423; math.Abs(got-want) > 1e-9 {
		t.Fatalf("新一笔除权前：CashTTM = %v, want %v", got, want)
	}
	// 一年一次、除权日提前两天：窗口里两笔只算新的。
	c.AddDividend("A", "2025-06-20", 1)
	c.AddDividend("A", "2026-06-18", 1.2)
	if got := c.CashTTM("A", "2026-06-18"); math.Abs(got-1.2) > 1e-9 {
		t.Fatalf("年度分红不应翻倍：%v", got)
	}
}
