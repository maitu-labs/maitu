package store

import (
	"path/filepath"
	"slices"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

// v7 终审 P2-7：同一件事被几个来源各发一遍时合并成一条，来源取并集；簇号不同但同题同时的也合并；隔几天的例行同题公告不合并。
func TestSecurityNewsMergesSameStory(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const hour, base = int64(3600_000), int64(1_797_858_000_000)
	item := func(id, source, title, cluster string, ts int64, importance int) ds.NewsItem {
		return ds.NewsItem{ID: id, Source: source, Title: title, ClusterID: cluster, TS: ts, Importance: importance, Codes: []string{"300750"}, Market: "cn"}
	}
	if _, err := st.SaveNews(t.Context(), []ds.NewsItem{
		item("ths:1", "ths_724", "宁德时代首列锂电池通用箱专列开行", "news:a", base, 1),
		item("em:1", "eastmoney_102", "宁德时代首列锂电池通用箱专列开行", "news:a", base-hour, 2),
		item("em:2", "eastmoney_102", "宁德时代钠电储能系统批量下线", "news:b", base-2*hour, 1),
		item("cls:2", "cls_telegraph", "宁德时代：钠电储能系统批量下线", "news:c", base-2*hour, 1),
		item("ann:1", "cninfo", "宁德时代关于回购进展的公告", "news:d", base-3*hour, 1),
		item("ann:2", "cninfo", "宁德时代关于回购进展的公告", "news:e", base-80*hour, 1),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := st.SecurityNews(t.Context(), "300750", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("应合并成 4 条，得到 %d：%+v", len(got), got)
	}
	if got[0].ID != "ths:1" || !slices.Equal(got[0].MergedIDs, []string{"em:1"}) || len(got[0].Sources) != 2 || got[0].Importance != 2 {
		t.Fatalf("同簇合并：%+v", got[0])
	}
	if len(got[1].Sources) != 2 || len(got[1].MergedIDs) != 1 {
		t.Fatalf("同题不同簇合并：%+v", got[1])
	}
	if two, err := st.SecurityNews(t.Context(), "300750", 2); err != nil || len(two) != 2 {
		t.Fatalf("条数上限按合并后算：%d %v", len(two), err)
	}
}
