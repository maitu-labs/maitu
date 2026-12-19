package tdx

import (
	"testing"

	"github.com/bensema/gotdx/proto"
)

// RU1：协议价格/指标值为 float32，转 float64 后带噪声（25.24→25.239999771118164）。
// 输出时价格按 2 位、指标值按 4 位四舍五入（北交所、科创板同样 2 位）。
func TestConvertTopBoardItemsRoundsFloat32Noise(t *testing.T) {
	f32 := func(x float32) float64 { return float64(x) }
	in := []proto.TopBoardItem{
		{Market: 1, Code: "688709", Price: f32(25.24), Value: f32(20.019)},
		{Market: 0, Code: "300044", Price: f32(1.64), Value: f32(-18.41)},
		{Market: 2, Code: "920001", Price: f32(12.34), Value: f32(3.14159)},
		{Market: 1, Code: "bad", Price: 1, Value: 1}, // 非法代码跳过
	}
	out := convertTopBoardItems(in)
	if len(out) != 3 {
		t.Fatalf("应跳过非法代码剩 3 条：%d", len(out))
	}
	if out[0].Price != 25.24 || out[0].Value != 20.019 {
		t.Fatalf("科创板价格应 2 位、值应 4 位：%+v", out[0])
	}
	if out[1].Price != 1.64 || out[1].Value != -18.41 {
		t.Fatalf("跌幅负值舍入错误：%+v", out[1])
	}
	if out[2].Price != 12.34 || out[2].Value != 3.1416 {
		t.Fatalf("北交所价格应同样 2 位、值 4 位四舍五入：%+v", out[2])
	}
}

// V2：行情主站只配一个地址，失败时从下一台开始轮换（下标可越界，按总数取模）。
func TestQuoteAddrOrderRotates(t *testing.T) {
	cases := []struct {
		total, start, n int
		want            []int
	}{
		{51, 0, 4, []int{0, 1, 2, 3}},
		{51, 49, 4, []int{49, 50, 0, 1}},
		{51, 53, 2, []int{2, 3}},
		{3, 1, 4, []int{1, 2, 0}},
		{0, 0, 4, nil},
	}
	for _, c := range cases {
		got := quoteAddrOrder(c.total, c.start, c.n)
		if len(got) != len(c.want) {
			t.Fatalf("%+v：得到 %v", c, got)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%+v：得到 %v", c, got)
			}
		}
	}
}

func TestFiveDayMainNetIsSuperPlusLarge(t *testing.T) {
	// 600519 实测（2026-12-18 收盘后）：超大 −1.12 亿、大单 −9.03 亿；“主力买入 − 卖出”只有 −0.05 亿，对不上。
	if got := fiveDayMainNet(-112217088, -902851456); got != -1015068544 {
		t.Fatalf("五日主力净额应等于超大单 + 大单：%v", got)
	}
}
