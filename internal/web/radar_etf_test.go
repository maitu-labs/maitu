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
