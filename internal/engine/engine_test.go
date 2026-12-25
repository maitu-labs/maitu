package engine

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
)

func TestAlignFastRolesRequireSameDay(t *testing.T) {
	raw := map[market.Role][]ds.Point{
		market.RoleClose:  {{Date: "2025-01-03"}, {Date: "2025-01-07"}},
		market.RoleAmount: {{Date: "2025-01-02", Value: 100}, {Date: "2025-01-06", Value: 123}},
	}
	got := Align(raw, 5).Series[market.RoleAmount]
	if !math.IsNaN(got[0]) || !math.IsNaN(got[1]) {
		t.Fatalf("跨日成交额 %v", got)
	}
}

func TestAlignFillAndCalendar(t *testing.T) {
	raw := map[market.Role][]ds.Point{
		market.RoleClose:     {{Date: "2026-01-05", Value: 1}, {Date: "2026-01-06", Value: 2}, {Date: "2026-01-07", Value: 3}, {Date: "2026-01-08", Value: 4}},
		market.RolePE:        {{Date: "2026-01-04", Value: 10}, {Date: "2026-01-07", Value: 11}}, // 01-04 为非交易日
		market.RoleMarginBuy: {{Date: "2026-01-05", Value: 5}, {Date: "2026-01-07", Value: 7}},
	}
	in := Align(raw, 1)
	pe, mb := in.Series[market.RolePE], in.Series[market.RoleMarginBuy]
	// PE 是慢变量：01-04 的值在 01-05 读入，可填充 1 天到 01-06；01-07 有新值，01-08 填充
	wantPE := []float64{10, 10, 11, 11}
	for i, w := range wantPE {
		if pe[i] != w {
			t.Fatalf("pe %v", pe)
		}
	}
	// 融资买入额不填充：01-06、01-08 缺失
	if mb[0] != 5 || !math.IsNaN(mb[1]) || mb[2] != 7 || !math.IsNaN(mb[3]) {
		t.Fatalf("margin %v", mb)
	}
	// 慢变量超过填充上限后缺失
	in2 := Align(map[market.Role][]ds.Point{
		market.RoleClose: raw[market.RoleClose],
		market.RolePE:    {{Date: "2026-01-05", Value: 10}},
	}, 1)
	if p := in2.Series[market.RolePE]; p[1] != 10 || !math.IsNaN(p[2]) {
		t.Fatalf("fill limit %v", p)
	}
}

func synthetic(n int) Inputs {
	r := rand.New(rand.NewPCG(7, 8))
	in := Inputs{Series: map[market.Role][]float64{}}
	d := time.Date(2010, 1, 4, 0, 0, 0, 0, time.UTC)
	price, pe := 3000.0, 12.0
	for len(in.Dates) < n {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			price *= 1 + (r.Float64()-0.5)*0.04
			pe *= 1 + (r.Float64()-0.5)*0.02
			in.Dates = append(in.Dates, d.Format("2006-01-02"))
			in.Series[market.RoleClose] = append(in.Series[market.RoleClose], price)
			in.Series[market.RolePE] = append(in.Series[market.RolePE], pe)
			in.Series[market.RoleBondY10] = append(in.Series[market.RoleBondY10], 2+r.Float64())
			in.Series[market.RoleAmount] = append(in.Series[market.RoleAmount], 1e12*(0.5+r.Float64()))
			in.Series[market.RoleFloatMV] = append(in.Series[market.RoleFloatMV], 5e13*(0.9+0.2*r.Float64()))
			in.Series[market.RoleMarginBuy] = append(in.Series[market.RoleMarginBuy], 8e10*(0.5+r.Float64()))
			in.Series[market.RoleBreadth] = append(in.Series[market.RoleBreadth], 100*r.Float64())
		}
		d = d.AddDate(0, 0, 1)
	}
	return in
}

func truncate(in Inputs, n int) Inputs {
	out := Inputs{Dates: in.Dates[:n], Series: map[market.Role][]float64{}}
	for k, v := range in.Series {
		out.Series[k] = v[:n]
	}
	return out
}

func sameF(a, b float64) bool { return (math.IsNaN(a) && math.IsNaN(b)) || math.Abs(a-b) < 1e-9 }

// 无未来函数：只用前 t+1 天数据算出的第 t 天结果，必须与用全量数据算出的第 t 天结果完全一致。
func TestComputeNoLookahead(t *testing.T) {
	p := DefaultParams()
	p.ValuationWindow, p.ValuationMinW, p.TimingWindow, p.TimingMinW = 300, 100, 200, 60
	in := synthetic(900)
	full := Compute(in, p)
	for _, n := range []int{150, 333, 501, 702, 900} {
		part := Compute(truncate(in, n), p)
		a, b := part[n-1], full[n-1]
		if !sameF(a.V, b.V) || !sameF(a.TS, b.TS) || !sameF(a.TBase, b.TBase) || !sameF(a.RSIW, b.RSIW) || a.Degraded != b.Degraded {
			t.Fatalf("day %d differs: partial=%+v full=%+v", n-1, a, b)
		}
	}
	last := full[len(full)-1]
	if math.IsNaN(last.V) || math.IsNaN(last.TS) || last.Tier == "" || last.Degraded {
		t.Fatalf("last day should be fully computed: %+v", last)
	}
	if last.TS < 0 || last.TS > 100 || last.V < 0 || last.V > 100 {
		t.Fatalf("scores out of range: %+v", last)
	}
}

func TestComputeDegradedAndDisabled(t *testing.T) {
	p := DefaultParams()
	p.TimingWindow, p.TimingMinW = 200, 60
	p.Weights[2] = 0 // 不启用 T3：没有广度数据也不算降级
	in := synthetic(400)
	delete(in.Series, market.RoleBreadth)
	in.Series[market.RoleMarginBuy][398] = math.NaN() // T2 用 T-1 数据：第 399 天的 T2 读的是第 398 天
	days := Compute(in, p)
	d := days[399]
	if !math.IsNaN(d.T[1]) || !d.Degraded || math.IsNaN(d.TBase) {
		t.Fatalf("one enabled dim missing should degrade, not drop: %+v", d)
	}
	if !math.IsNaN(d.T[2]) {
		t.Fatal("T3 is disabled and should stay NaN")
	}
	if days[300].Degraded {
		t.Fatal("disabled T3 must not count as degraded")
	}
	// 两个已启用维度缺失 → 当日 T 不计算
	in.Series[market.RoleAmount][399] = math.NaN()
	if d := Compute(in, p)[399]; !math.IsNaN(d.TBase) {
		t.Fatalf("two missing dims should drop T: %+v", d)
	}
}

func TestTierHysteresis(t *testing.T) {
	p := DefaultParams() // 便宜 ≤30，昂贵 ≥70，滞回 5
	seq := []float64{40, 29, 33, 35.5, 32, 71, 66, 64}
	want := []string{TierFair, TierCheap, TierCheap, TierFair, TierFair, TierExpensive, TierExpensive, TierFair}
	prev := ""
	for i, v := range seq {
		prev = nextTier(prev, v, p)
		if prev != want[i] {
			t.Fatalf("step %d v=%v: got %s want %s", i, v, prev, want[i])
		}
	}
	if nextTier(TierCheap, math.NaN(), p) != "" {
		t.Fatal("NaN V should have no tier")
	}
}

func TestDefaultParamsValid(t *testing.T) {
	if err := DefaultParams().Validate(); err != nil {
		t.Fatal(err)
	}
	p := DefaultParams()
	p.TimingMinW = p.TimingWindow + 1
	p.Weights = [4]float64{}
	if err := p.Validate(); err == nil {
		t.Fatal("invalid params accepted")
	}
}

// 方案 C：跳过二次分位后，T_pct 即 T_base。
func TestSkipTPct(t *testing.T) {
	p := DefaultParams()
	p.TimingWindow, p.TimingMinW, p.SkipTPct = 200, 60, true
	days := Compute(synthetic(400), p)
	d := days[399]
	if math.IsNaN(d.TBase) || d.TPct != d.TBase {
		t.Fatalf("tPct should equal tBase: %+v", d)
	}
}

// 缺失维度只影响它自己（设计文档 §3.5）：整段没有广度数据时，即使广度权重为 1，也与不启用广度完全一致，
// 不会把每一天都标成降级日（此前 job.LoadInputs 只改了参数副本，温度计因此整段不发信号）。
func TestComputeAbsentDimensionIsDisabled(t *testing.T) {
	p := DefaultParams()
	p.TimingWindow, p.TimingMinW = 200, 60
	in := synthetic(400)
	delete(in.Series, market.RoleBreadth)
	enabled := Compute(in, p) // 广度权重 1，但没有数据
	q := p
	q.Weights[2] = 0
	disabled := Compute(in, q)
	for i := range enabled {
		a, b := enabled[i], disabled[i]
		if a.Degraded != b.Degraded || (a.TBase != b.TBase && !(math.IsNaN(a.TBase) && math.IsNaN(b.TBase))) {
			t.Fatalf("day %d: absent breadth %+v vs disabled %+v", i, a, b)
		}
	}
	// 其余维度预热完成之后（分位窗口最少 60 天，加上均值与 T-1 的几天），缺广度不应让任何一天降级。
	for i, d := range enabled[200:] {
		if d.Degraded || math.IsNaN(d.TBase) {
			t.Fatalf("day %d: absent breadth must not degrade or drop T: %+v", 200+i, d)
		}
	}
}

// 维度从原始数据第一次有值起才算开始：开始前不降级，开始后当日缺数照常降级。
func TestComputeDimensionStartsWithItsData(t *testing.T) {
	p := DefaultParams()
	p.TimingWindow, p.TimingMinW = 200, 60
	in := synthetic(400)
	breadth := in.Series[market.RoleBreadth]
	for i := 0; i < 250; i++ {
		breadth[i] = math.NaN() // 个股日线从第 250 天才有
	}
	breadth[390] = math.NaN() // 开始之后某天缺数
	days := Compute(in, p)
	if d := days[200]; d.Degraded || math.IsNaN(d.TBase) {
		t.Fatalf("before breadth starts the day should use the other dims without degrading: %+v", d)
	}
	if d := days[390]; !d.Degraded || math.IsNaN(d.TBase) {
		t.Fatalf("a gap after breadth started should degrade: %+v", d)
	}
	// 广度百分位的预热期（已开始、但还算不出分位）同样按缺数降级，与其他维度的口径一致
	if d := days[260]; !d.Degraded {
		t.Fatalf("warm-up after the data started counts as missing: %+v", d)
	}
}

// 只有一个维度有值时不算 T（避免历史早期单一维度冒充温度），除非参数本身只启用了一个维度。
func TestComputeNeedsTwoValuedDims(t *testing.T) {
	p := DefaultParams()
	p.TimingWindow, p.TimingMinW = 200, 60
	in := synthetic(400)
	delete(in.Series, market.RoleBreadth)
	for _, role := range []market.Role{market.RoleAmount, market.RoleFloatMV, market.RoleMarginBuy} {
		for i := 0; i < 300; i++ {
			in.Series[role][i] = math.NaN() // 成交额、流通市值、两融从第 300 天才有：之前只有 T4（RSI）
		}
	}
	if d := Compute(in, p)[250]; !math.IsNaN(d.TBase) || d.Degraded {
		t.Fatalf("only T4 has started: T should not be computed: %+v", d)
	}
	single := p
	single.Weights = [4]float64{0, 0, 0, 1}
	if d := Compute(in, single)[250]; math.IsNaN(d.TBase) || d.Degraded {
		t.Fatalf("a single enabled dim should still give T: %+v", d)
	}
}

// v7 H2：降级日写明缺哪个维度（只算启用的维度）。
func TestMissingDims(t *testing.T) {
	nan := math.NaN()
	d := Day{T: [4]float64{40, nan, 55, 60}}
	if got := MissingDims(d, [4]float64{1, 1, 1, 1}); len(got) != 1 || got[0] != "两融杠杆" {
		t.Fatalf("%v", got)
	}
	d.T[2] = nan
	if got := MissingDims(d, [4]float64{1, 1, 0, 1}); len(got) != 1 || got[0] != "两融杠杆" {
		t.Fatalf("没启用的维度不算缺：%v", got)
	}
	if got := MissingDims(Day{T: [4]float64{1, 2, 3, 4}}, [4]float64{1, 1, 1, 1}); got != nil {
		t.Fatalf("不缺：%v", got)
	}
}

func TestNoScore(t *testing.T) {
	if !NoScore(Day{TS: math.NaN()}) || NoScore(Day{TS: 31.1}) {
		t.Fatal("NoScore")
	}
}
