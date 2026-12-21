package quote

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/bensema/gotdx/proto"
)

// tdxVarint 按通达信变长整数编码（proto.getprice 的逆过程）：首字节 bit7 续接、bit6 符号、低 6 位数据，后续字节每字节 7 位。
func tdxVarint(v int) []byte {
	neg := v < 0
	if neg {
		v = -v
	}
	first := byte(v & 0x3f)
	if neg {
		first |= 0x40
	}
	v >>= 6
	out := []byte{first}
	for v > 0 {
		out[len(out)-1] |= 0x80
		out = append(out, byte(v&0x7f))
		v >>= 7
	}
	return out
}

func code6(code string) [6]byte {
	var b [6]byte
	copy(b[:], code)
	return b
}

// 防回归：用 gotdx 自己的解码器解析按协议编码的报文（价格是真实单位的整数：基金为厘、个股与指数为分），
// 再经本仓库的换算，必须还原成真实价格。gotdx 若改了前缀表或换算口径（比如把 16 开头也当三位小数），
// 这里会立刻失败，提醒同步改 tdxunit.go，避免“双重除以 10”。
func TestGotdxUnitAssumptions(t *testing.T) {
	cases := []struct {
		k     Key
		raw   int     // 协议里的整数价格
		price float64 // 真实价格
	}{
		{Key{KindFund, "510300"}, 4076, 4.076},
		{Key{KindFund, "159919"}, 4262, 4.262},
		{Key{KindFund, "161725"}, 611, 0.611},
		{Key{KindFund, "501018"}, 1907, 1.907},
		{Key{KindFund, "508000"}, 1584, 1.584},
		{Key{KindFund, "180101"}, 1378, 1.378},
		{Key{KindFund, "511010"}, 141977, 141.977},
		{Key{KindStock, "600519"}, 152201, 1522.01},
		{Key{KindStock, "000001"}, 1197, 11.97},
		{Key{KindIndex, "sh000300"}, 400322, 4003.22},
		{Key{KindIndex, "sz399001"}, 1081257, 10812.57},
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	for _, c := range cases {
		// 逐笔：count=1，时间（当日分钟数）、价格差值、量、笔数、方向、未知字段
		tick := binary.LittleEndian.AppendUint16(nil, 1)
		tick = binary.LittleEndian.AppendUint16(tick, 10*60+5)
		for _, v := range []int{c.raw, 12, 3, 0, 0} {
			tick = append(tick, tdxVarint(v)...)
		}
		td := proto.NewGetTransactionData(&proto.GetTransactionDataRequest{Market: uint16(c.k.Market()), Code: code6(c.k.Symbol()), Count: 1})
		if err := td.ParseResponse(&proto.RespHeader{}, tick); err != nil {
			t.Fatal(err)
		}
		if got := c.k.detailPrice(td.Response().List[0].Price); !near(got, c.price) {
			t.Errorf("%s tick: gotdx %v → %v, want %v", c.k, td.Response().List[0].Price, got, c.price)
		}

		// 分时：count=1、保留 2 字节，价格、均价（放大 100 倍）、量
		minute := binary.LittleEndian.AppendUint16(nil, 1)
		minute = binary.LittleEndian.AppendUint16(minute, 0)
		for _, v := range []int{c.raw, c.raw * 100, 50} {
			minute = append(minute, tdxVarint(v)...)
		}
		md := proto.NewGetMinuteTimeData(&proto.GetMinuteTimeDataRequest{Market: uint16(c.k.Market()), Code: code6(c.k.Symbol())})
		if err := md.ParseResponse(&proto.RespHeader{}, minute); err != nil {
			t.Fatal(err)
		}
		p := md.Response().List[0]
		if got := c.k.detailPrice(p.Price); !near(got, c.price) {
			t.Errorf("%s minute: gotdx %v → %v, want %v", c.k, p.Price, got, c.price)
		}
		if got := c.k.detailAvg(p.Avg); !near(got, c.price) {
			t.Errorf("%s minute avg: gotdx %v → %v, want %v", c.k, p.Avg, got, c.price)
		}

		// 批量报价：保留 2 + 条数 2；市场、代码、活跃度；基准价与差值……五档、尾部字段
		q := binary.LittleEndian.AppendUint16(nil, 0)
		q = binary.LittleEndian.AppendUint16(q, 1)
		q = append(q, c.k.Market())
		cc := code6(c.k.Symbol())
		q = append(q, cc[:]...)
		q = binary.LittleEndian.AppendUint16(q, 0)
		for _, v := range []int{c.raw, -2, 0, 3, -5, 0, 0, 100, 1} { // 现价、昨收差、开、高、低差、时间、特殊价、总量、现量
			q = append(q, tdxVarint(v)...)
		}
		q = binary.LittleEndian.AppendUint32(q, math.Float32bits(1e6))
		for _, v := range []int{0, 0, 0, 0} {
			q = append(q, tdxVarint(v)...)
		}
		for i := 0; i < 5; i++ {
			for _, v := range []int{-1 - i, 1 + i, 10, 20} { // 买价差、卖价差、买量、卖量
				q = append(q, tdxVarint(v)...)
			}
		}
		q = append(q, make([]byte, 2+4+2+2)...)
		sq := proto.NewGetSecurityQuotes(&proto.GetSecurityQuotesRequest{})
		if err := sq.ParseResponse(&proto.RespHeader{}, q); err != nil {
			t.Fatal(err)
		}
		item := sq.Response().List[0]
		if got := c.k.quotePrice(item.Price); !near(got, c.price) {
			t.Errorf("%s quote: gotdx %v → %v, want %v", c.k, item.Price, got, c.price)
		}
		unit := 100.0
		if tdxTrueUnit(c.k) == 1000 {
			unit = 1000
		}
		if got, want := c.k.quotePrice(item.PreClose), float64(c.raw-2)/unit; !near(got, want) {
			t.Errorf("%s preClose: %v, want %v", c.k, got, want)
		}
		if got, want := c.k.quotePrice(item.Bid1), float64(c.raw-1)/unit; !near(got, want) {
			t.Errorf("%s bid1: %v, want %v", c.k, got, want)
		}
	}
}
