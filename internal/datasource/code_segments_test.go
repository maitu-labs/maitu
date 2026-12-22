package datasource

import "testing"

// 302 是创业板换码号段（302132 中航成飞）；53、55 是沪市 ETF 新号段（530050、551000）。漏掉的号段会让证券清单、
// 补名、板块广度、同步都看不到这些证券（v7 终审 P2-6）。
func TestCodeSegments(t *testing.T) {
	for code, want := range map[string]string{
		"302132": KindStock, "300750": KindStock, "301073": KindStock, "530050": KindFund, "551000": KindFund, "510300": KindFund,
		"200056": "", "900915": "", "303001": "", "880501": "",
	} {
		if got := KindOf(code); got != want {
			t.Errorf("KindOf(%s) = %q, want %q", code, got, want)
		}
	}
	if !IsChiNext("302132") || !IsChiNext("300750") || IsChiNext("000001") {
		t.Error("IsChiNext")
	}
	if def, ok := LookupStrategyIndex("000922"); !ok || def.Name != "中证红利" {
		t.Errorf("000922 = %+v %v", def, ok)
	}
}
