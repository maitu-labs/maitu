package screen

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"testing"
)

func TestFromQueryMatchesScreenerParams(t *testing.T) {
	q, _ := url.ParseQuery("kind=all&q=+银行+&peMax=20&pePctMax=30.5&mvMin=50&amtMin=abc&aboveMa200=1&watched=1&industry=880471&board=&industryPePctMax=40&ret20Min=-5")
	f := FromQuery(q)
	if f.Kind != "all" || f.Q != "银行" || f.AboveMA200 != "1" || !f.Watched || f.Industry != "880471" || f.Board != "" {
		t.Fatalf("strings: %+v", f)
	}
	for name, got := range map[string]*float64{"peMax": f.PEMax, "pePctMax": f.PEPctMax, "mvMin": f.MVMin, "industryPePctMax": f.IndustryPEPctMax, "ret20Min": f.Ret20Min} {
		if got == nil {
			t.Errorf("%s not parsed", name)
		}
	}
	if *f.PEPctMax != 30.5 || *f.Ret20Min != -5 {
		t.Errorf("values: pePct=%v ret20=%v", *f.PEPctMax, *f.Ret20Min)
	}
	if f.AmtMin != nil || f.PEMin != nil {
		t.Errorf("unparseable / absent numbers must stay unset: amt=%v peMin=%v", f.AmtMin, f.PEMin)
	}
	if !f.Active() || !f.UsesCurrentState() {
		t.Error("filter with conditions should be active and flag current-state conditions")
	}
}

func TestCheckRangesPrefixAndMarket(t *testing.T) {
	for query, want := range map[string]string{
		"priceMin=5&priceMax=4":         "价格下限 5 高于上限 4",
		"turnoverMin=3&turnoverMax=2.5": "换手率下限 3 高于上限 2.5",
		"prefix=0a":                     "代码前缀",
		"market=nasdaq":                 "上市板块只支持",
	} {
		q, _ := url.ParseQuery(query)
		f := FromQuery(q)
		if err := f.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", query, err, want)
		}
	}
	for _, query := range []string{"priceMin=4&priceMax=4", "priceMin=4", "prefix=00，60、300&market=main,star", ""} {
		q, _ := url.ParseQuery(query)
		f := FromQuery(q)
		if err := f.Check(); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
}

func TestExcludeCondition(t *testing.T) {
	q, _ := url.ParseQuery("exclude=+881385%2C白酒+")
	f := FromQuery(q)
	if f.Exclude != "881385,白酒" || !f.Active() || !f.UsesCurrentState() || f.Check() != nil {
		t.Fatalf("%+v", f)
	}
	for _, bad := range []string{strings.Repeat("银行,", MaxExclude+1), strings.Repeat("长", 31)} {
		if (&Filter{Exclude: bad}).Check() == nil {
			t.Errorf("accepted %d runes", len([]rune(bad)))
		}
	}
	// 旧方案没有这一项：输出不多出字段，回测任务的编号不变。
	if b, _ := json.Marshal(Filter{MVMin: new(50.0)}); string(b) != `{"mvMin":50}` {
		t.Fatalf("json %s", b)
	}
}

func TestActiveAndValidate(t *testing.T) {
	var nilFilter *Filter
	if nilFilter.Active() || (&Filter{Kind: "stock"}).Active() {
		t.Error("kind alone is not a condition")
	}
	if (&Filter{PEMax: new(20.0)}).UsesCurrentState() {
		t.Error("valuation conditions are point-in-time")
	}
	for _, f := range []Filter{
		{Kind: "bond"},
		{AboveMA200: "yes"},
		{PEMax: new(math.NaN())},
		{MVMin: new(math.Inf(1))},
		{Q: string(make([]rune, 41))},
	} {
		if f.Validate() == nil {
			t.Errorf("accepted %+v", f)
		}
	}
	f := Filter{Industry: " 银行 ", Q: " 600 "}
	if err := f.Validate(); err != nil || f.Industry != "银行" || f.Q != "600" {
		t.Fatalf("trim: %+v %v", f, err)
	}
	// JSON 键名与选股页查询参数一致，未设置的条件不输出。
	b, _ := json.Marshal(Filter{PEPctMax: new(30.0), AboveMA200: "0"})
	if string(b) != `{"pePctMax":30,"aboveMa200":"0"}` {
		t.Fatalf("json: %s", b)
	}
}
