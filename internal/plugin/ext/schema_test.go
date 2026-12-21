package ext

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
)

// 协议 JSON Schema（docs/plugin-protocol/schema）与宿主 Go 结构体保持一致的契约测试。

const schemaDir = "../../../docs/plugin-protocol/schema"

func readSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(schemaDir, name))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s 不是合法 JSON：%v", name, err)
	}
	return out
}

// decodeStrict 把 v 重新编码后严格解码进 target：Schema 示例里出现 Go 结构体没有的字段时失败。
func decodeStrict(t *testing.T, where string, v any, target any) {
	t.Helper()
	b, _ := json.Marshal(v)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		t.Errorf("%s 的示例无法解码进 %T：%v\n%s", where, target, err, b)
	}
}

func jsonTags(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func schemaProps(obj map[string]any) []string {
	props, _ := obj["properties"].(map[string]any)
	out := make([]string, 0, len(props))
	for k := range props {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestSchemaFilesAreJSON(t *testing.T) {
	entries, err := os.ReadDir(schemaDir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			readSchema(t, e.Name())
			n++
		}
	}
	if n < 7 {
		t.Fatalf("schema 文件只有 %d 个", n)
	}
}

func TestManifestSchemaMatchesStruct(t *testing.T) {
	s := readSchema(t, "manifest.schema.json")
	if got, want := schemaProps(s), jsonTags(reflect.TypeFor[plugin.Manifest]()); !slices.Equal(got, want) {
		t.Fatalf("manifest.schema.json 字段 %v 与 plugin.Manifest %v 不一致", got, want)
	}
	for i, ex := range s["examples"].([]any) {
		var m plugin.Manifest
		decodeStrict(t, "manifest example", ex, &m)
		if err := m.Validate(); err != nil {
			t.Errorf("manifest example %d 未通过校验：%v", i, err)
		}
	}
}

func TestDatasetsJSONMatchesHost(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(schemaDir, "datasets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Datasets []ds.DatasetSchema `json:"datasets"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(file.Datasets, ds.DatasetSchemas()) {
		t.Fatal("docs/plugin-protocol/schema/datasets.json 与 internal/datasource/dataset.go 不一致，请重新生成")
	}
}

// examples 解码进宿主结构体。
func TestMarketSchemaExamplesDecode(t *testing.T) {
	targets := map[string]func() any{
		"market.meta.result":           func() any { return new(ds.MarketMeta) },
		"market.calendar.result":       func() any { return new(struct{ Days []ds.MarketDay }) },
		"securities.list.result":       func() any { return new(securityPage) },
		"securities.search.result":     func() any { return new(securityPage) },
		"quotes.snapshot.result":       func() any { return new(ds.QuoteSnapshot) },
		"bars.daily.result":            func() any { return new(struct{ Bars []ds.MarketDailyBar }) },
		"bars.intraday.result":         func() any { return new(struct{ Bars []ds.IntradayBar }) },
		"corporate.actions.result":     func() any { return new(struct{ Items []ds.CorporateAction }) },
		"fundamentals.snapshot.result": func() any { return new(struct{ Items []ds.MarketFundamental }) },
		// v8-G0
		"events.upcoming.result":      func() any { return new(ds.MarketEvents) },
		"estimates.snapshot.result":   func() any { return new(ds.MarketEstimates) },
		"news.list.result":            func() any { return new(ds.MarketNews) },
		"financials.quarterly.result": func() any { return new(struct{ Items []ds.MarketFinancial }) },
	}
	checkExamples(t, "market_source.schema.json", targets)
}

func TestLifecycleSchemaExamplesDecode(t *testing.T) {
	checkExamples(t, "lifecycle.schema.json", map[string]func() any{
		"initializeResult":  func() any { return new(initResult) },
		"healthCheckResult": func() any { return new(HealthReport) },
	})
	checkExamples(t, "rpc.schema.json", map[string]func() any{
		"error": func() any { return new(rpcError) },
	})
	checkExamples(t, "dataset_source.schema.json", map[string]func() any{
		"dataset.list.result":  func() any { return new(struct{ Datasets []ds.DatasetInfo }) },
		"dataset.fetch.params": func() any { return new(ds.DatasetRequest) },
	})
	checkExamples(t, "news_source.schema.json", map[string]func() any{
		"news.fetch.result": func() any { return new(newsPage) },
	})
}

func checkExamples(t *testing.T, file string, targets map[string]func() any) {
	t.Helper()
	defs, _ := readSchema(t, file)["$defs"].(map[string]any)
	for name, mk := range targets {
		def, ok := defs[name].(map[string]any)
		if !ok {
			t.Errorf("%s 缺少 $defs.%s", file, name)
			continue
		}
		examples, _ := def["examples"].([]any)
		if len(examples) == 0 {
			t.Errorf("%s $defs.%s 没有 examples", file, name)
		}
		for _, ex := range examples {
			decodeStrict(t, file+"#"+name, ex, mk())
		}
	}
}

// collectPatterns 递归取出 Schema 中全部 pattern。
func collectPatterns(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if s, ok := child.(string); ok && k == "pattern" {
				*out = append(*out, s)
				continue
			}
			collectPatterns(child, out)
		}
	case []any:
		for _, child := range x {
			collectPatterns(child, out)
		}
	}
}

// Schema 的 pattern 要能被 Go（RE2）和 JSON Schema 常用的 ECMA-262 实现同时编译：不用 \uXXXX 这类只有 ECMA 认的写法。
func TestSchemaPatternsCompileInGo(t *testing.T) {
	entries, err := os.ReadDir(schemaDir)
	if err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			collectPatterns(readSchema(t, e.Name()), &patterns)
		}
	}
	if len(patterns) < 10 {
		t.Fatalf("only %d patterns found", len(patterns))
	}
	for _, p := range patterns {
		if _, err := regexp.Compile(p); err != nil {
			t.Errorf("pattern %q 无法用 Go regexp 编译：%v", p, err)
		}
		if strings.Contains(p, `\u`) {
			t.Errorf("pattern %q 使用了 \\u 转义，Go regexp 不支持，请改用 \\x", p)
		}
	}
	if !slices.Contains(patterns, symbolRE.String()) {
		t.Errorf("宿主代码校验 %q 与 Schema 不一致", symbolRE.String())
	}
}
