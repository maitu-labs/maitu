package store

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

func seedExcludeBoards(t *testing.T, st *Store) {
	t.Helper()
	if err := st.ReplaceBoardSync(t.Context(), BoardSyncResult{
		Boards: []Board{
			{Code: "881385", Name: "银行", Kind: boardIndustryL1}, {Code: "881393", Name: "非银金融", Kind: boardIndustryL1}, {Code: "881386", Name: "全国性银行", Kind: BoardIndustry},
			{Code: "881394", Name: "证券", Kind: BoardIndustry}, {Code: "881418", Name: "房地产开发", Kind: BoardIndustry}, {Code: "880516", Name: "ST板块", Kind: BoardConcept},
		},
		Members:      map[string][]string{"881385": {"600001"}, "881386": {"600001"}, "881393": {"600002"}, "881394": {"600002"}, "881418": {"600003", "600004"}, "880516": {"600004"}},
		SyncedBoards: []string{"881385", "881386", "881393", "881394", "881418", "880516"}, CompleteKinds: []string{boardIndustryL1, BoardIndustry, BoardConcept}, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
}

// 先取“只要”的，再去掉“排除”的；没有行业信息的股票与基金保留；认不出的名称报错并给相近的。
func TestScreenerMatcherExclude(t *testing.T) {
	st := openFactorStore(t)
	seedExcludeBoards(t, st)
	primary, err := st.AllPrimaryIndustries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	rows := []ScreenerRow{{Code: "600001", Kind: "stock"}, {Code: "600002", Kind: "stock"}, {Code: "600003", Kind: "stock"}, {Code: "600004", Kind: "stock"},
		{Code: "600005", Kind: "stock"}, {Code: "510300", Kind: "fund"}} // 600005 没有行业信息
	for _, c := range []struct {
		f        screen.Filter
		want     []string
		excluded []string
	}{
		{screen.Filter{Exclude: "银行"}, []string{"600002", "600003", "600004", "600005"}, []string{"银行"}},
		{screen.Filter{Exclude: "地产, 券商"}, []string{"600001", "600005"}, []string{"房地产开发", "证券"}},
		{screen.Filter{Exclude: "881385,881385,银行股"}, []string{"600002", "600003", "600004", "600005"}, []string{"银行"}},
		{screen.Filter{Exclude: "金融"}, []string{"600003", "600004", "600005"}, []string{"银行", "非银金融"}},
		{screen.Filter{Industry: "房地产开发", Exclude: "ST板块"}, []string{"600003"}, []string{"ST板块"}},
		{screen.Filter{Industry: "房地产开发", Exclude: "房地产开发"}, nil, []string{"房地产开发"}},
		{screen.Filter{Kind: "all", Exclude: "银行"}, []string{"600002", "600003", "600004", "600005", "510300"}, []string{"银行"}},
		{screen.Filter{}, []string{"600001", "600002", "600003", "600004", "600005"}, nil},
	} {
		m, err := st.NewScreenerMatcher(t.Context(), c.f, nil)
		if err != nil {
			t.Fatalf("%+v: %v", c.f, err)
		}
		matched, _ := m.Apply(rows, primary)
		var got, names []string
		for _, r := range matched {
			got = append(got, r.Code)
		}
		for _, b := range m.Excluded {
			names = append(names, b.Name)
		}
		if !slices.Equal(got, c.want) || !slices.Equal(names, c.excluded) {
			t.Errorf("%+v: got %v (%v), want %v (%v)", c.f, got, names, c.want, c.excluded)
		}
	}
	var unknown *ExcludeNotFoundError
	if _, err := st.NewScreenerMatcher(t.Context(), screen.Filter{Exclude: "银行,ST概念股票"}, nil); err != nil {
		t.Errorf("suffixes should not matter: %v", err)
	}
	if _, err := st.NewScreenerMatcher(t.Context(), screen.Filter{Exclude: "银行,元宇宙"}, nil); !errors.As(err, &unknown) || !strings.Contains(err.Error(), "没识别出要排除的“元宇宙”") {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := openFactorStore(t).NewScreenerMatcher(t.Context(), screen.Filter{Exclude: "银行"}, nil); err == nil || !strings.Contains(err.Error(), "先在数据页同步") {
		t.Errorf("no boards: %v", err)
	}
}

// 多因子回测与选股页用同一套排除。
func TestMultiFactorScreenCodesExclude(t *testing.T) {
	st := openFactorStore(t)
	seedExcludeBoards(t, st)
	const day = "2026-12-11"
	kinds, bars := map[string]string{}, map[string][]ds.StockBar{}
	for _, c := range []string{"600001", "600002", "600003", "600004", "600005"} {
		kinds[c], bars[c] = "stock", []ds.StockBar{{Date: day, Close: 10, Mult: 1}}
	}
	upsertKinds(t, st, kinds)
	if err := st.SaveStockBars(t.Context(), "fixture", bars); err != nil {
		t.Fatal(err)
	}
	got, err := st.MultiFactorSource(day, time.Now().Format(time.DateOnly)).ScreenCodes(t.Context(), day, screen.Filter{Exclude: "881385,881394"})
	if want := map[string]bool{"600003": true, "600004": true, "600005": true}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("%v %v", got, err)
	}
}
