package store

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

// v4 P18（复评 P2-4）：按簇合并改为分批倒序扫之后，结果要与“每个簇取最新一条（ts、id 最大）→ 按翻页游标过滤 → 倒序取前 N”
// 完全一致。参照结果用不合并的查询取出全部满足条件的行，在测试里按定义算，和实现的扫法相互独立。
func TestNewsCollapseMatchesGroupMaxDefinition(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	now := time.Now()
	rng := rand.New(rand.NewSource(18))
	sources := []string{"cls_telegraph", "sina_724", "eastmoney_notice", "wallstreetcn"}
	codes := []string{"600519", "000001", "300750", ""}
	var items []ds.NewsItem
	for i := range 360 {
		// 时间有并列（同一秒多条）；约一半带簇，簇里 1–6 条
		ts := now.Add(-time.Duration(rng.Intn(40*3600)) * time.Second).Truncate(time.Minute).UnixMilli()
		cluster := ""
		if rng.Intn(2) == 0 {
			cluster = fmt.Sprintf("c%d", rng.Intn(60))
		}
		var cs []string
		if c := codes[rng.Intn(len(codes))]; c != "" {
			cs = []string{c}
		}
		items = append(items, ds.NewsItem{
			ID: fmt.Sprintf("%s:%03d", sources[i%len(sources)], i), Source: sources[i%len(sources)], TS: ts, FirstSeen: ts,
			Title: fmt.Sprintf("资讯 %d", i), Importance: rng.Intn(4), ClusterID: cluster, Codes: cs, Market: "cn",
		})
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	var readIDs []string
	for i := 0; i < len(items); i += 7 {
		readIDs = append(readIDs, items[i].ID)
	}
	if _, err := st.MarkNewsRead(ctx, readIDs, now); err != nil {
		t.Fatal(err)
	}

	key := func(r NewsRecord) string {
		if r.ClusterID != "" {
			return r.ClusterID
		}
		return r.ID
	}
	newer := func(a, b NewsRecord) bool { return a.TS > b.TS || (a.TS == b.TS && a.ID > b.ID) }
	expect := func(q NewsQuery) []string {
		all := q
		all.Collapse, all.Before, all.BeforeID, all.Limit = "", 0, "", 500
		rows, err := st.News(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) >= 500 {
			t.Fatal("reference needs every matching row")
		}
		best := map[string]NewsRecord{}
		for _, r := range rows {
			if b, ok := best[key(r)]; !ok || newer(r, b) {
				best[key(r)] = r
			}
		}
		var reps []NewsRecord
		for _, r := range best {
			if q.Before > 0 && !(r.TS < q.Before || (q.BeforeID != "" && r.TS == q.Before && r.ID < q.BeforeID)) {
				continue
			}
			reps = append(reps, r)
		}
		slices.SortFunc(reps, func(a, b NewsRecord) int {
			if newer(a, b) {
				return -1
			}
			return 1
		})
		var ids []string
		for _, r := range reps[:min(len(reps), q.Limit)] {
			ids = append(ids, r.ID)
		}
		return ids
	}
	got := func(q NewsQuery) []string {
		rows, err := st.News(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	filters := []NewsQuery{
		{}, {HideNoise: true}, {Category: NewsCatMine}, {Unread: true}, {MinImportance: 2}, {Unread: true, MinImportance: 1, HideNoise: true}, {Codes: []string{"300750"}},
	}
	checked := 0
	for _, f := range filters {
		for _, limit := range []int{1, 5, 50, 300} {
			q := f
			q.Collapse, q.Limit, q.Now = "cluster", limit, now.UnixMilli()
			first := got(q)
			if want := expect(q); strings.Join(first, ",") != strings.Join(want, ",") {
				t.Fatalf("filter %+v limit %d:\n got  %v\n want %v", f, limit, first, want)
			}
			checked++
			// 翻页：游标取这一页最后一条（带 id 与只有时间两种）
			if len(first) == 0 {
				continue
			}
			lastRows, _ := st.News(ctx, NewsQuery{IDs: []string{first[len(first)-1]}, Limit: 1})
			for _, withID := range []bool{true, false} {
				p := q
				p.Before = lastRows[0].TS
				if withID {
					p.BeforeID = lastRows[0].ID
				}
				if g, want := got(p), expect(p); strings.Join(g, ",") != strings.Join(want, ",") {
					t.Fatalf("filter %+v limit %d before %d/%v:\n got  %v\n want %v", f, limit, p.Before, withID, g, want)
				}
				checked++
			}
		}
	}
	// “与我相关”的筛选写法（不相关子查询）与逐行 EXISTS 的写法结果一致
	ids := func(cond string) string {
		rows, err := st.db.QueryContext(ctx, `SELECT n.id FROM news_item n WHERE `+cond+` ORDER BY n.id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return strings.Join(out, ",")
	}
	if a, b := ids(newsMineSQL), ids(newsMineFilterSQL); a != b || a == "" {
		t.Fatalf("mine filter differs:\n exists %s\n in     %s", a, b)
	}
	if checked < 50 {
		t.Fatalf("only %d cases checked", checked)
	}
}
