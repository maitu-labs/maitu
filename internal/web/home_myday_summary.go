package web

import (
	"context"
	"fmt"
	"math"
	"strings"

	"market-thermometer/internal/job"
)

// v4 P8：“我的今天”每行一句原因（方案 7.2 第 2 条）。规则合成：最要紧的那条原因打头，再说所属行业同期涨跌
// （跟随行业还是个股自己的走势）、盘中异动、公告与资讯、均线、放量、近期事件；大涨大跌却没有公告时明说“没查到”。
// 句子里的每一部分都来自同一行的原因标签或全市场扫描的行业行情，标签就是依据；不做方向判断、不给买卖建议。

// mydayIndustry 是一只股票所属（二级）行业今天的涨跌。OK=false 表示没有行业成分或行业行情。
type mydayIndustry struct {
	Name string
	Pct  float64 // 小数
	OK   bool
}

// mydayIndustries 返回按代码查所属行业涨跌的函数：行业成分来自本地通达信行业（云图同源），
// 涨跌来自本轮全市场扫描的行业板块行情；板块行情缺失时用扫描里该行业成分股成交额加权的平均涨跌估算。
func (s *Server) mydayIndustries(ctx context.Context, snap *job.HomeMarketSnapshot) func(code string) mydayIndustry {
	none := func(string) mydayIndustry { return mydayIndustry{} }
	if snap == nil {
		return none
	}
	primary, _, _, err := s.cloudIndustry(ctx, s.cloudState())
	if err != nil || len(primary) == 0 {
		return none
	}
	board := boardPctMap(snap.Boards)
	est := map[string]float64{}
	return func(code string) mydayIndustry {
		b, ok := primary[code]
		if !ok || b.Name == "" {
			return mydayIndustry{}
		}
		if pct, ok := board[b.Code]; ok {
			return mydayIndustry{Name: b.Name, Pct: pct, OK: true}
		}
		if pct, ok := est[b.Code]; ok {
			return mydayIndustry{Name: b.Name, Pct: pct, OK: !math.IsNaN(pct)}
		}
		var sum, w float64
		for c, ind := range primary {
			if ind.Code != b.Code {
				continue
			}
			if st, ok := snap.Stocks[c]; ok && st.Price > 0 && st.PreClose > 0 && st.Amount > 0 {
				sum += (st.Price/st.PreClose - 1) * st.Amount
				w += st.Amount
			}
		}
		pct := math.NaN()
		if w > 0 {
			pct = sum / w
		}
		est[b.Code] = pct
		return mydayIndustry{Name: b.Name, Pct: pct, OK: !math.IsNaN(pct)}
	}
}

// reasonPhrase 是一条原因在句子里的说法（异动写明是盘中异动、均线带均线价位）。
func reasonPhrase(r mydayReason) string {
	switch r.Kind {
	case "unusual":
		return "盘中异动 " + r.Text
	case "ma":
		if r.Detail != "" {
			return r.Text + "（" + r.Detail + "）"
		}
	}
	return r.Text
}

// industryPhrase：大涨大跌时说跟随行业还是个股自己走；没有涨跌原因时只报行业涨跌。
func industryPhrase(pct *float64, moved bool, ind mydayIndustry) string {
	if !ind.OK {
		return ""
	}
	word := func(x float64) string {
		if x < 0 {
			return "跌"
		}
		return "涨"
	}
	ip := ind.Pct
	switch {
	case !moved || pct == nil:
		return fmt.Sprintf("所属行业%s %s", ind.Name, pctWord(ip))
	case math.Abs(ip) < 0.005:
		return fmt.Sprintf("同行业%s基本持平（%s），是个股自己的走势", ind.Name, pctWord(ip))
	case (*pct < 0) == (ip < 0) && math.Abs(ip) >= 0.01:
		return fmt.Sprintf("同行业%s也%s %.1f%%", ind.Name, word(ip), math.Abs(ip)*100)
	case (*pct < 0) != (ip < 0):
		return fmt.Sprintf("同行业%s反而%s %.1f%%", ind.Name, word(ip), math.Abs(ip)*100)
	default:
		return fmt.Sprintf("同行业%s只%s %.1f%%", ind.Name, word(ip), math.Abs(ip)*100)
	}
}

// pctWord：“+1.2%”“−0.3%”（小数入参，一位小数，用真正的减号）。
func pctWord(x float64) string {
	v := x * 100
	if math.Abs(v) < 0.05 {
		return "0.0%"
	}
	if v > 0 {
		return fmt.Sprintf("+%.1f%%", v)
	}
	return fmt.Sprintf("−%.1f%%", -v)
}

// mydaySummary 合成一行的原因句（纯函数）：“大跌 6.1%：同行业半导体也跌 3.3%，盘中异动 14:52 大单卖出 等 15 条，没查到今天的相关公告”。
func mydaySummary(row mydayRow, ind mydayIndustry) string {
	if len(row.Reasons) == 0 {
		return ""
	}
	moved, bigMove, hasNews := false, false, false
	for _, r := range row.Reasons {
		switch r.Kind {
		case "move":
			moved = true
			bigMove = bigMove || r.Sev >= 2
		case "news":
			hasNews = true
		}
	}
	lead := reasonPhrase(row.Reasons[0])
	var parts []string
	if p := industryPhrase(row.Pct, moved, ind); p != "" {
		parts = append(parts, p)
	}
	for _, r := range row.Reasons[1:] {
		if len(parts) >= 4 {
			break
		}
		parts = append(parts, reasonPhrase(r))
	}
	if bigMove && !hasNews {
		parts = append(parts, "没查到今天的相关公告")
	}
	if len(parts) == 0 {
		return lead
	}
	return lead + "：" + strings.Join(parts, "，")
}
