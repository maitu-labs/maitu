package job

import (
	"net/url"
	"path/filepath"
	"testing"

	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 方案带二级行业的“排除”“只要”或行业内分位时，战绩留档与选股页选出的是同一批。
func TestPresetTopAppliesIndustryConditions(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "preset.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.ReplaceBoardSync(t.Context(), store.BoardSyncResult{
		Boards:       []store.Board{{Code: "881386", Name: "全国性银行", Kind: store.BoardIndustry}, {Code: "881130", Name: "酿酒", Kind: store.BoardIndustry}},
		Members:      map[string][]string{"881386": {"600001", "600002"}, "881130": {"600003"}},
		SyncedBoards: []string{"881386", "881130"}, CompleteKinds: []string{store.BoardIndustry}, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	var rows []store.ScreenerRow
	for i, code := range []string{"600001", "600002", "600003", "600004"} { // 600004 没有行业信息
		rows = append(rows, store.ScreenerRow{Code: code, Kind: "stock", Close: 10, TotalMV: new(float64(400 - 100*i))})
	}
	for query, want := range map[string]string{"exclude=881386": "600003,600004", "industry=881386": "600001,600002", "": "600001,600002,600003,600004"} {
		q, _ := url.ParseQuery(query)
		top, err := PresetTop(t.Context(), st, screen.Preset{ID: "x", Query: q}, rows, 10)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for i, r := range top {
			if i > 0 {
				got += ","
			}
			got += r.Code
		}
		if got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
	if _, err := PresetTop(t.Context(), st, screen.Preset{ID: "x", Query: url.Values{"exclude": {"不存在的行业"}}}, rows, 10); err == nil {
		t.Error("unknown industry must be an error, not silently ignored")
	}
}
