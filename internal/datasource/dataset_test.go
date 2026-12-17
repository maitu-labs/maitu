package datasource

import (
	"encoding/json"
	"strings"
	"testing"
)

func rawRows(t *testing.T, s string) []map[string]json.RawMessage {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestDatasetSchemasDefined(t *testing.T) {
	for _, id := range []string{"cn.limit_up_pool", "cn.limit_down_pool", "cn.limit_break_pool", "cn.limit_ladder", "cn.limit_stats", "cn.anomaly_reason", "cn.board_list", "cn.board_members", "cn.financials", "cn.financial_indicators"} {
		s, ok := DatasetSchemaOf(id)
		if !ok || s.MaxRows <= 0 || len(s.Fields) == 0 {
			t.Errorf("dataset %s: %+v", id, s)
		}
		names := map[string]bool{}
		for _, f := range s.Fields {
			if names[f.Name] {
				t.Errorf("%s: duplicate field %s", id, f.Name)
			}
			names[f.Name] = true
			switch f.Type {
			case FieldString, FieldNumber, FieldInt, FieldBool, FieldDate, FieldTime, FieldCode6:
			default:
				t.Errorf("%s.%s: unknown type %q", id, f.Name, f.Type)
			}
		}
	}
	if _, ok := DatasetSchemaOf("xx.anything"); ok {
		t.Fatal("unknown dataset defined")
	}
}

func TestDatasetCleanRows(t *testing.T) {
	s, _ := DatasetSchemaOf("cn.anomaly_reason")
	rows, err := s.CleanRows(rawRows(t, `[{"date":"2026-12-17","code":"600519","time":"09:31","reason":"  白酒\u0000提价 ","extra":"dropped","name":null}]`))
	if err != nil {
		t.Fatal(err)
	}
	row := rows[0]
	if row["reason"] != "白酒提价" || row["time"] != "09:31" || len(row) != 4 {
		t.Fatalf("row %v", row)
	}
	if _, has := row["name"]; has {
		t.Fatal("null optional field kept")
	}
	long := strings.Repeat("长", 3000)
	rows, err = s.CleanRows(rawRows(t, `[{"date":"2026-12-17","code":"600519","reason":"`+long+`"}]`))
	if err != nil || len([]rune(rows[0]["reason"].(string))) != 2000 {
		t.Fatalf("truncate: %v", err)
	}
	pool, _ := DatasetSchemaOf("cn.limit_up_pool")
	for _, bad := range []struct{ row, want string }{
		{`{"code":"600519"}`, "缺少必填字段 date"},
		{`{"date":"2026/12/17","code":"600519"}`, "YYYY-MM-DD"},
		{`{"date":"2026-12-17","code":"60051"}`, "6 位数字"},
		{`{"date":"2026-12-17","code":"600519","boardCount":1.5}`, "整数"},
		{`{"date":"2026-12-17","code":"600519","sealAmount":"很多"}`, "数值"},
		{`{"date":"2026-12-17","code":"600519","firstTime":"25:00"}`, "HH:MM"},
		{`{"date":"2026-12-17","code":"600519","name":123}`, "字符串"},
	} {
		if _, err := pool.CleanRows(rawRows(t, "["+bad.row+"]")); err == nil || !strings.Contains(err.Error(), bad.want) || !strings.Contains(err.Error(), "第 1 行") {
			t.Errorf("%s: want %q, got %v", bad.row, bad.want, err)
		}
	}
	// 同花顺插件追加的可选字段：布尔值按布尔校验，缺省时不出现。
	rows, err = pool.CleanRows(rawRows(t, `[{"date":"2026-12-17","code":"600519","isSt":false,"maxSealAmount":2.5e8},{"date":"2026-12-17","code":"000001"}]`))
	if err != nil || rows[0]["isSt"] != false || rows[0]["maxSealAmount"] != 2.5e8 {
		t.Fatalf("optional fields: %v %v", rows, err)
	}
	if _, has := rows[1]["isNew"]; has {
		t.Fatal("missing optional bool must stay absent, not false")
	}
	if _, err := pool.CleanRows(rawRows(t, `[{"date":"2026-12-17","code":"600519","isNew":"yes"}]`)); err == nil || !strings.Contains(err.Error(), "布尔") {
		t.Fatalf("bool type not enforced: %v", err)
	}
	fin, _ := DatasetSchemaOf("cn.financials")
	rows, err = fin.CleanRows(rawRows(t, `[{"code":"600519","periodEnd":"2024-12-31","period":"annual","fiscalYear":2024,"revenue":174144000000,"basicEps":68.5,"cash":null}]`))
	if err != nil || rows[0]["fiscalYear"] != int64(2024) || rows[0]["basicEps"] != 68.5 {
		t.Fatalf("financials: %v %v", rows, err)
	}
	if _, has := rows[0]["cash"]; has {
		t.Fatal("null 科目必须保持缺失，不能补 0")
	}
	if _, err := fin.CleanRows(rawRows(t, `[{"code":"600519"}]`)); err == nil || !strings.Contains(err.Error(), "periodEnd") {
		t.Fatalf("periodEnd must be required: %v", err)
	}
	many := make([]map[string]json.RawMessage, pool.MaxRows+1)
	if _, err := pool.CleanRows(many); err == nil {
		t.Fatal("row cap not enforced")
	}
}

func TestMergeSourceHealth(t *testing.T) {
	host := "plugin:merge_test/api.example.com"
	MergeSourceHealth(SourceHealth{Host: host, Requests: 3, Successes: 2, Failures: 1, LastStatus: 200})
	MergeSourceHealth(SourceHealth{Host: host, Requests: 2, Successes: 2, LastStatus: 200})
	MergeSourceHealth(SourceHealth{}) // 空主机名忽略
	for _, h := range SourceHealthSnapshot() {
		if h.Host == host {
			if h.Requests != 5 || h.Successes != 4 || h.Failures != 1 || h.LastAt.IsZero() {
				t.Fatalf("merged %+v", h)
			}
			return
		}
	}
	t.Fatal("merged host missing")
}
