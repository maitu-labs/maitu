package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"market-thermometer/internal/store/storetest"
)

func openThsStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "ths.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }

// T2：迁移幂等。
func TestThsMigrationIdempotent(t *testing.T) {
	st := openThsStore(t)
	if err := st.migrateThs(); err != nil {
		t.Fatalf("重复迁移：%v", err)
	}
}

// T2：涨停池按天按类整体替换；可选字段缺失读出为 nil（不补 0）；别的日期、别的类别不受影响。
func TestLimitPoolReplaceAndNulls(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	day := "2026-12-17"
	first := []LimitPoolRow{
		{Date: day, Code: "600001", Name: "甲", Reason: "机器人", FirstTime: "09:31", SealAmount: f64(1.2e8), BoardText: "3天2板", BoardCount: i64(2)},
		{Date: day, Code: "600002", Name: "乙"},
		{Date: "2026-12-16", Code: "600003"}, // 日期不符，忽略
		{Date: day, Code: "600001"},          // 重复代码，忽略
	}
	if err := st.ReplaceLimitPool(ctx, day, LimitKindUp, "ths-finance", first, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceLimitPool(ctx, day, LimitKindBreak, "ths-finance", []LimitPoolRow{{Date: day, Code: "600009", OpenCount: i64(3)}}, 1); err != nil {
		t.Fatal(err)
	}
	got, err := st.LimitPool(ctx, day, LimitKindUp)
	if err != nil || len(got) != 2 {
		t.Fatalf("涨停池：%v %+v", err, got)
	}
	by := map[string]LimitPoolRow{}
	for _, r := range got {
		by[r.Code] = r
	}
	if b := by["600002"]; b.SealAmount != nil || b.BoardCount != nil || b.ChangePct != nil || b.Reason != "" {
		t.Fatalf("缺失字段应为空：%+v", b)
	}
	if a := by["600001"]; a.SealAmount == nil || *a.SealAmount != 1.2e8 || a.BoardCount == nil || *a.BoardCount != 2 || a.Reason != "机器人" {
		t.Fatalf("已有字段应保留：%+v", a)
	}
	// 盘中开板的股票离开涨停池：整体替换后不再出现。
	if err := st.ReplaceLimitPool(ctx, day, LimitKindUp, "ths-finance", []LimitPoolRow{{Date: day, Code: "600002"}}, 2); err != nil {
		t.Fatal(err)
	}
	got, _ = st.LimitPool(ctx, day)
	if len(got) != 2 {
		t.Fatalf("替换后应剩涨停 1 + 炸板 1：%+v", got)
	}
	hist, err := st.LimitPoolForStock(ctx, "600009", "2026-12-01")
	if err != nil || len(hist) != 1 || hist[0].Kind != LimitKindBreak || hist[0].OpenCount == nil || *hist[0].OpenCount != 3 {
		t.Fatalf("个股历史：%v %+v", err, hist)
	}
}

func TestLimitStatsUpsert(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	if _, ok, err := st.LimitStatsOn(ctx, "2026-12-17"); err != nil || ok {
		t.Fatalf("没有数据时 ok=false：%v %v", ok, err)
	}
	if err := st.UpsertLimitStats(ctx, []LimitStats{{Date: "2026-12-17", LimitUp: i64(56), MaxBoard: i64(5), Source: "x", UpdatedAt: 1}}); err != nil {
		t.Fatal(err)
	}
	s, ok, err := st.LimitStatsOn(ctx, "2026-12-17")
	if err != nil || !ok || s.LimitUp == nil || *s.LimitUp != 56 || s.LimitDown != nil || s.SealRate != nil {
		t.Fatalf("统计：%v %+v", err, s)
	}
}

// T2：当日异动原因整体替换；个股区间拉取只追加不删除。
func TestAnomalyReplaceAndUpsert(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	day := "2026-12-17"
	if err := st.ReplaceAnomaliesOn(ctx, day, "ths-finance", []Anomaly{
		{Date: day, Code: "600001", Time: "10:01", Tag: "拉升", Reason: "订单超预期"},
		{Date: day, Code: "600002", Reason: "无时间也能存"},
		{Date: day, Code: "600003", Reason: ""}, // 没有原因，忽略
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAnomalies(ctx, "ths-finance", []Anomaly{{Date: "2026-12-15", Code: "600001", Reason: "旧原因"}}, 2); err != nil {
		t.Fatal(err)
	}
	on, err := st.AnomaliesOn(ctx, day, nil)
	if err != nil || len(on) != 2 {
		t.Fatalf("当日：%v %+v", err, on)
	}
	if err := st.ReplaceAnomaliesOn(ctx, day, "ths-finance", []Anomaly{{Date: day, Code: "600001", Time: "10:01", Tag: "拉升", Reason: "新原因"}}, 3); err != nil {
		t.Fatal(err)
	}
	mine, err := st.AnomaliesOn(ctx, day, []string{"600001", "600002"})
	if err != nil || len(mine) != 1 || mine[0].Reason != "新原因" {
		t.Fatalf("替换后：%v %+v", err, mine)
	}
	hist, err := st.AnomaliesForStock(ctx, "600001", "2026-12-01", 10)
	if err != nil || len(hist) != 2 || hist[0].Date != day {
		t.Fatalf("个股：%v %+v", err, hist)
	}
}

// v7-W7：全市场当日拉取不带时间、按代码补取的带时间，同一天同一原因只返回带时间的一条；库里两条都还在。
func TestAnomalySameDayDedupe(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	day, old := "2026-12-18", "2026-12-17"
	if err := st.ReplaceAnomaliesOn(ctx, day, "ths-finance", []Anomaly{
		{Date: day, Code: "002045", Tag: "涨停", Reason: "消费电子 + 机器人"},
		{Date: day, Code: "600002", Reason: "只有全市场这一条"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAnomalies(ctx, "ths-finance", []Anomaly{
		{Date: day, Code: "002045", Time: "09:25:15", Tag: "涨停", Reason: "消费电子 + 机器人"},
		// 过去的日期：标签不同但原文相同，也算同一条。
		{Date: old, Code: "002045", Reason: "旧原因"},
		{Date: old, Code: "002045", Time: "10:01:00", Tag: "拉升", Reason: "旧原因"},
		// 同一天两个不同时刻的异动各自保留。
		{Date: old, Code: "002045", Time: "13:30:00", Tag: "拉升", Reason: "午后再拉"},
	}, 2); err != nil {
		t.Fatal(err)
	}
	hist, err := st.AnomaliesForStock(ctx, "002045", "2026-12-01", 30)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range hist {
		got = append(got, a.Date+" "+a.Time+" "+a.Reason)
	}
	want := []string{day + " 09:25:15 消费电子 + 机器人", old + " 13:30:00 午后再拉", old + " 10:01:00 旧原因"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("个股去重：\n got %q\nwant %q", got, want)
	}
	on, err := st.AnomaliesOn(ctx, day, nil)
	if err != nil || len(on) != 2 {
		t.Fatalf("当日全市场：%v %+v", err, on)
	}
	// limit 按去重后的条数截断。
	if two, err := st.AnomaliesForStock(ctx, "002045", "2026-12-01", 2); err != nil || len(two) != 2 || two[1].Reason != "午后再拉" {
		t.Fatalf("limit：%v %+v", err, two)
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM cn_anomaly WHERE code='002045'`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("库里的行不删：%v %d", err, n)
	}
}

func TestThsBoardsReplace(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	if err := st.ReplaceThsBoards(ctx, "ths-finance", []ThsBoard{{ID: "B1", Name: "机器人", Category: "concept"}, {ID: "B2", Name: "白酒", Category: "industry"}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceThsBoardMembers(ctx, "B1", []ThsBoardMember{{Code: "600001", Name: "甲"}, {Code: "600002"}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceThsBoardMembers(ctx, "B2", []ThsBoardMember{{Code: "600001"}}, 1); err != nil {
		t.Fatal(err)
	}
	concepts, err := st.ThsBoards(ctx, "concept")
	if err != nil || len(concepts) != 1 || concepts[0].Members != 2 {
		t.Fatalf("概念：%v %+v", err, concepts)
	}
	of, err := st.ThsStockBoards(ctx, "600001", "")
	if err != nil || len(of) != 2 {
		t.Fatalf("个股所属：%v %+v", err, of)
	}
	// 新列表里没有 B2：连同成分一起删除。
	if err := st.ReplaceThsBoards(ctx, "ths-finance", []ThsBoard{{ID: "B1", Name: "机器人", Category: "concept"}}, 2); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.ThsBoardMembers(ctx, "B2"); len(m) != 0 {
		t.Fatalf("下市板块成分应删除：%+v", m)
	}
	if m, _ := st.ThsBoardMembers(ctx, "B1"); len(m) != 2 {
		t.Fatalf("保留板块成分不动：%+v", m)
	}
}

func bp(v bool) *bool { return &v }

// T2b：#87 的可选字段入库；缺失时读出为 nil（不补 0、不补 false）。
func TestThsOptionalFields(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	day := "2026-12-17"
	if err := st.ReplaceLimitPool(ctx, day, LimitKindUp, "ths-finance", []LimitPoolRow{
		{Date: day, Code: "600001", MaxSealAmount: f64(5e8), IsST: bp(false), IsNew: bp(true)},
		{Date: day, Code: "600002"},
	}, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceLimitPool(ctx, day, LimitKindLadder, "ths-finance", []LimitPoolRow{{Date: day, Code: "600001", SealNextDay: bp(true)}}, 1); err != nil {
		t.Fatal(err)
	}
	pool, _ := st.LimitPool(ctx, day)
	by := map[string]LimitPoolRow{}
	for _, r := range pool {
		by[r.Kind+r.Code] = r
	}
	a := by[LimitKindUp+"600001"]
	if a.MaxSealAmount == nil || *a.MaxSealAmount != 5e8 || a.IsST == nil || *a.IsST || a.IsNew == nil || !*a.IsNew {
		t.Fatalf("可选字段：%+v", a)
	}
	if b := by[LimitKindUp+"600002"]; b.MaxSealAmount != nil || b.IsST != nil || b.IsNew != nil {
		t.Fatalf("缺失为 nil：%+v", b)
	}
	if l := by[LimitKindLadder+"600001"]; l.SealNextDay == nil || !*l.SealNextDay {
		t.Fatalf("连板天梯 sealNextDay：%+v", l)
	}
	if err := st.UpsertLimitStats(ctx, []LimitStats{{Date: day, TouchedLimitUp: i64(70), Promotion2: f64(0.35), Promotion5Plus: f64(0.1), Source: "x", UpdatedAt: 1}}); err != nil {
		t.Fatal(err)
	}
	s, ok, err := st.LimitStatsOn(ctx, day)
	if err != nil || !ok || s.TouchedLimitUp == nil || *s.TouchedLimitUp != 70 || s.Promotion2 == nil || *s.Promotion2 != 0.35 || s.Promotion3 != nil || s.Promotion5Plus == nil {
		t.Fatalf("涨停统计可选字段：%v %+v", err, s)
	}
	if err := st.ReplaceAnomaliesOn(ctx, day, "ths-finance", []Anomaly{{Date: day, Code: "600001", Reason: "r", Keywords: "机器人、减速器", SourceID: "abc"}}, 1); err != nil {
		t.Fatal(err)
	}
	an, _ := st.AnomaliesForStock(ctx, "600001", day, 5)
	if len(an) != 1 || an[0].Keywords != "机器人、减速器" || an[0].SourceID != "abc" {
		t.Fatalf("异动原因可选字段：%+v", an)
	}
}

// T2b：已经按旧表结构建过表的库，升级后补上新列，旧行的新列为 NULL。
func TestThsMigrationAddsColumns(t *testing.T) {
	st := openThsStore(t)
	ctx := context.Background()
	if _, err := st.db.Exec(`DROP TABLE cn_limit_stats; CREATE TABLE cn_limit_stats (date TEXT PRIMARY KEY, limit_up INTEGER, limit_down INTEGER,
		limit_break INTEGER, seal_rate REAL, promotion_rate REAL, max_board INTEGER, source TEXT NOT NULL, updated_at INTEGER NOT NULL);
		INSERT INTO cn_limit_stats(date,limit_up,source,updated_at) VALUES('2026-12-16',8,'x',1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateThs(); err != nil {
		t.Fatal(err)
	}
	s, ok, err := st.LimitStatsOn(ctx, "2026-12-16")
	if err != nil || !ok || *s.LimitUp != 8 || s.TouchedLimitUp != nil || s.Promotion2 != nil {
		t.Fatalf("旧行升级后：%v %+v", err, s)
	}
}
