package news

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseFixturesNormalizesNews(t *testing.T) {
	root := filepath.Join("testdata")
	body, err := os.ReadFile(filepath.Join(root, "eastmoney.json"))
	if err != nil {
		t.Fatal(err)
	}
	items, cursor, err := parseJSON("eastmoney_101", body)
	if err != nil {
		t.Fatal(err)
	}
	if cursor != "123456" || len(items) != 1 || items[0].Codes[0] != "600000" || items[0].URL != "" || items[0].Content != "摘要 正文" || items[0].Importance != 0 {
		t.Fatalf("eastmoney parse=%+v cursor=%q", items, cursor)
	}
	body, err = os.ReadFile(filepath.Join(root, "sina.json"))
	if err != nil {
		t.Fatal(err)
	}
	items, _, err = parseJSON("sina_724", body)
	if err != nil || len(items) != 1 || items[0].Market != "cn" {
		t.Fatalf("sina parse=%+v err=%v", items, err)
	}
	body, err = os.ReadFile(filepath.Join(root, "rss.xml"))
	if err != nil {
		t.Fatal(err)
	}
	items, _, err = parseRSS("coindesk_rss", body)
	if err != nil || len(items) != 1 || items[0].Content != "Plain text" || items[0].URL == "" {
		t.Fatalf("rss parse=%+v err=%v", items, err)
	}
	encoded, _ := json.Marshal(items)
	if len(encoded) == 0 {
		t.Fatal("empty fixture output")
	}
}

func TestNormalizeCodePrefixTable(t *testing.T) {
	checks := map[string]string{"1.600000": "600000", "0.000001": "000001"}
	for input, want := range checks {
		parts := []rune(input)
		got := normalizeCode(string(parts[2:]), string(parts[0]))
		if got != want {
			t.Fatalf("%s got %s want %s", input, got, want)
		}
	}
	if got := normalizeCode("830000", "2"); got != "" {
		t.Fatalf("unsupported market prefix was accepted: %q", got)
	}
}

func TestNewsParsingUsesKnownListsAndShanghaiTime(t *testing.T) {
	items, _, err := parseJSON("wallstreetcn", []byte(`{"data":{"items":[{"id":"1","title":"央行","display_time":1733187600}],"related_themes":[{"id":"fake","title":"不要入库"}]}}`))
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	if got := time.UnixMilli(items[0].TS).UTC().Format(time.RFC3339); got != "2024-12-03T01:00:00Z" {
		t.Fatalf("display_time parsed as %s", got)
	}
	if got := parseTimestamp("2026-12-03 09:00:00"); got != time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("Shanghai timestamp=%d", got)
	}
}

func TestParseOKXAnnouncementDetailsFixture(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "okx_announce.json"))
	if err != nil {
		t.Fatal(err)
	}
	items, _, err := parseJSON("okx_announce", body)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("expected OKX announcement details to be expanded")
	}
	if items[0].TS != 1796198422056 {
		t.Fatalf("pTime was not parsed, got %d", items[0].TS)
	}
	if items[0].URL == "" || items[0].Title == "" {
		t.Fatalf("incomplete OKX announcement: %+v", items[0])
	}
}

func TestParseEastmoneyNoticeFields(t *testing.T) {
	body := []byte(`{"data":{"list":[{"art_code":"AN202612031832341901","title":"交控科技公告","display_time":"2026-12-03 16:40:03:691","codes":[{"stock_code":"688015","market_code":"1"}]}]}}`)
	items, _, err := parseJSON("eastmoney_notice", body)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	item := items[0]
	if len(item.Codes) != 1 || item.Codes[0] != "688015" {
		t.Fatalf("codes=%v", item.Codes)
	}
	if item.TS != time.Date(2026, 12, 3, 8, 40, 3, 691000000, time.UTC).UnixMilli() {
		t.Fatalf("timestamp=%d", item.TS)
	}
	if item.URL != "https://data.eastmoney.com/notices/detail/688015/AN202612031832341901.html" {
		t.Fatalf("url=%q", item.URL)
	}
}

func TestEastmoneyNoticeUsesEiTimeBeforeNoticeDate(t *testing.T) {
	items, _, err := parseJSON("eastmoney_notice", []byte(`{"data":{"list":[{"art_code":"A1","title":"公告","codes":[{"stock_code":"600000"}],"eiTime":"2026-12-03 09:00:00","notice_date":"2026-12-02 09:00:00"}]}}`))
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	want := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC).UnixMilli()
	if items[0].TS != want {
		t.Fatalf("eiTime was not preferred: got=%d want=%d", items[0].TS, want)
	}
}

func TestNewsCodeExtractionAndRSSDate(t *testing.T) {
	m := map[string]any{"stockList": []any{"90.BK0800", "1.600000", "1.000001", "150.011668", "116.012606"}, "content": "涨跌（600519.SH） 830000 920001 0.000123"}
	got := extractCodes(m)
	joined := strings.Join(got, ",")
	if strings.Contains(joined, "BK0800") || strings.Contains(joined, "011668") || strings.Contains(joined, "012606") || strings.Contains(joined, "000123") || strings.Contains(joined, "000001") || !strings.Contains(joined, "600519") || strings.Contains(joined, "830000") || strings.Contains(joined, "920001") {
		t.Fatalf("codes=%v", got)
	}
	if ts := parseRSSDate("Thu, 03 Dec 2026 01:00:00 GMT"); ts != time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("rss ts=%d", ts)
	}
}

func TestSourceImportanceOnlyCountsEastmoney102(t *testing.T) {
	if got, _ := sourceImportance("eastmoney_101", map[string]any{"titleColor": 3}, nil); got != 0 {
		t.Fatalf("eastmoney 101 titleColor should not add importance: %d", got)
	}
	if got, _ := sourceImportance("eastmoney_102", map[string]any{"titleColor": 3}, nil); got != 1 {
		t.Fatalf("eastmoney 102 titleColor should add one point: %d", got)
	}
}

func TestSourceImportanceRaisesWallstreetScoreDirectly(t *testing.T) {
	if got, _ := sourceImportance("wallstreetcn", map[string]any{"score": 2}, nil); got != 2 {
		t.Fatalf("score=2 should add two points: %d", got)
	}
	if got, _ := sourceImportance("wallstreetcn", map[string]any{"score": 3}, nil); got != 3 {
		t.Fatalf("score=3 should add three points: %d", got)
	}
}

func TestParseJin10DataFieldsAndLock(t *testing.T) {
	items, _, err := parseJSON("jin10", []byte(`{"data":[{"id":"1","data":{"content":"金十快讯","lock":false,"important":1}},{"id":"2","data":{"content":"VIP","lock":true}}]}`))
	if err != nil || len(items) != 1 || items[0].Title != "金十快讯" || items[0].Importance != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
}

func TestSinaBracketHeadlineBecomesTitle(t *testing.T) {
	body := []byte(`{"result":{"data":{"feed":{"list":[{"id":1,"rich_text":"【中央气象台发布暴雪黄色预警：局地新增积雪深度可达12厘米以上】中央气象台12月19日10时发布暴雪黄色预警","create_time":"2026-12-19 10:07:00"}]}}}}`)
	items, _, err := parseJSON("sina_724", body)
	if err != nil || len(items) != 1 {
		t.Fatalf("sina parse=%+v err=%v", items, err)
	}
	if items[0].Title != "中央气象台发布暴雪黄色预警：局地新增积雪深度可达12厘米以上" || !strings.HasPrefix(items[0].Content, "【中央气象台发布暴雪黄色预警") {
		t.Fatalf("标题只留【】里的部分，正文保留全文：%+v", items[0])
	}
}
