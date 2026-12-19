package datasource

import "testing"

func TestNewsHeadline(t *testing.T) {
	cases := map[string]string{
		"【中央气象台发布暴雪黄色预警：局地新增积雪深度可达12厘米以上】中央气象台12月19日10时发布暴雪黄色预警": "中央气象台发布暴雪黄色预警：局地新增积雪深度可达12厘米以上",
		"【尊界汽车发布召回补偿方案】记者获悉，尊界汽车正式启动召回":                          "尊界汽车发布召回补偿方案",
		"【三部门联合调查组发布“尊界V800事件”调查结果】":                             "三部门联合调查组发布“尊界V800事件”调查结果",
		"【早报】隔夜美股全线上涨":     "",
		"尊界汽车发布召回补偿方案":     "",
		"【没有右括号的半截文字没有右括号": "",
	}
	for in, want := range cases {
		if got := NewsHeadline(in); got != want {
			t.Errorf("%q → %q，想要 %q", in, got, want)
		}
	}
}
