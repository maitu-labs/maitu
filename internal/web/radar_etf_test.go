package web

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// v7-W3：估值雷达表行的“对应 ETF”取自后端 job.IndexETF 这一张表；没有映射的指数和全收益指数不给。
// 输出时复制条目，不改缓存的快照。
func TestWriteRadarAddsMappedETFWithoutTouchingSnapshot(t *testing.T) {
	snapshot := radarResp{Items: []radarRow{
		{Code: "000300", Name: "沪深300"},
		{Code: "H00300", Name: "沪深300全收益", IsTR: true},
		{Code: "000905", Name: "中证500"},
	}}
	rec := httptest.NewRecorder()
	writeRadar(rec, snapshot, func(code string) string { return "ETF" + code })
	var got struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 3 || got.Items[0]["etf"] != "510300" || got.Items[0]["etfName"] != "ETF510300" {
		t.Fatalf("hs300 should map to 510300: %v", got.Items)
	}
	if _, ok := got.Items[1]["etf"]; ok {
		t.Fatalf("total-return index has no ETF: %v", got.Items[1])
	}
	if _, ok := got.Items[2]["etf"]; ok {
		t.Fatalf("unmapped index should omit etf: %v", got.Items[2])
	}
	if snapshot.Items[0].ETF != "" {
		t.Fatal("writeRadar must not mutate the cached snapshot")
	}
}

// v7-W3 评审第 4 条：看盘页认得的指数才标 watchable；全收益指数不标。000922 中证红利在 v9 L13-B 加进指数名单后可以打开。
func TestRadarMarksWatchableIndices(t *testing.T) {
	out := radarWithETF([]radarRow{{Code: "000300"}, {Code: "000852"}, {Code: "000922"}, {Code: "H00300", IsTR: true}}, nil)
	want := []bool{true, true, true, false}
	for i, item := range out {
		if item.Watchable != want[i] {
			t.Fatalf("%s watchable = %v, want %v", item.Code, item.Watchable, want[i])
		}
	}
}

// v7-W3 评审第 5 条：ETF 名称查到一次就进缓存；没查到（名称同步中）下次再查。
func TestRadarETFNameCache(t *testing.T) {
	var c radarState
	calls := 0
	empty := func(string) string { calls++; return "" }
	named := func(string) string { calls++; return "沪深300ETF" }
	if c.etfName("510300", empty) != "" || c.etfName("510300", named) != "沪深300ETF" {
		t.Fatal("name not looked up again after an empty result")
	}
	if c.etfName("510300", named) != "沪深300ETF" || calls != 2 {
		t.Fatalf("cached name should not be looked up again, calls=%d", calls)
	}
}
