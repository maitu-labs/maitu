package eastmoney

import (
	"strings"
	"testing"
)

func TestListedUnit(t *testing.T) {
	const body = `var fS_name = "标普500ETF华夏";var fS_code = "159655";
 var Data_netWorthTrend = [{"x":1797955200000,"y":1.8019},{"x":1798041600000,"y":1.8087,"equityReturn":0.38,"unitMoney":""}];
 var Data_ACWorthTrend = [[1798041600000,9.9]];`
	u, err := parseListedUnit([]byte(body), "159655")
	if err != nil || u.Date != "2026-12-24" || u.NAV != 1.8087 {
		t.Fatalf("%+v %v", u, err)
	}
	for _, tc := range [][2]string{
		{"159655", "159656"}, {"1.8087", "0"}, {"1.8087", "0.90435"}, {"0.38", "3.8"},
		{`"unitMoney":""`, `"unitMoney":"每份折算2份"`}, {"1798041600000", "1798041600001"},
		{"标普500ETF华夏", "联接基金A"}, {"标普500ETF华夏", "标普ETF联接A"},
		{"标普500ETF华夏", "标普LOF美元"}, {"标普500ETF华夏", "石油LOFC"}, {"标普500ETF华夏", "石油LOF(USD)"},
	} {
		if _, err := parseListedUnit([]byte(strings.Replace(body, tc[0], tc[1], 1)), "159655"); err == nil {
			t.Errorf("不应接收 %v", tc)
		}
	}
	for _, name := range []string{"纳指ETF国泰", "易方达纳斯达克100ETF联接(QDII-LOF)A(人民币)", "华安标普全球石油指数(LOF)A", "国投瑞银白银期货(LOF)A", "黄金ETF华安", "国债ETF国泰"} {
		if !listedShare(name) {
			t.Errorf("漏了 %s", name)
		}
	}
}
