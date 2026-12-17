package web

// 美股 K 线读盘与风险地图（方案 U3）：
//
//   - 日线口径与美股日 K 相同：不复权存、按拆股前复权（分红不调价），日期是美东当地日期；只读美东已定稿的日 K，
//     常规时段里今天这根还没收盘，读的是上一交易日（Pending）。
//   - 美股没有涨跌停：不标涨跌停、一字板，风险地图不给涨跌停价与提示。
//   - 风险地图 1 股起买，最小价位按价格分档（≥1 美元 0.01、<1 美元 0.0001），价格与账户都是美元（设置页“美股账户规模”）。
//     指数不能直接买卖，不给风险地图；指数的价位写“点”。
//   - 五因子评分在美股上单独回测（docs/ux-review/2026-12-18-us-readbar.md），不沿用 A 股结论；未达标，只作描述。

import (
	"context"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

const usReadbarSrc = "本地美股日线（美东日期，按拆股前复权，分红不调价；只用已收盘的日 K）"

// usReadbarScoreStatus 是美股五因子评分的回测验证状态：2026-12-18 在标普500 + 纳指100 当前成分上回测未达标
// （按月配对不如同月随机入场、同持有期跑输 SPY 与 QQQ），见 docs/ux-review/2026-12-18-us-readbar.md。
// 分数只作描述，结论不出“可买”，文案与 A 股一致。
const usReadbarScoreStatus = scoreStatusFailed

// usReadbar 计算一只美股最后一根已收盘日 K 的读盘结果与风险地图；本地没有日线时先向插件补（与日 K 接口同一套节流）。
func (s *Server) usReadbar(ctx context.Context, code string) (*stockReadbar, error) {
	info := s.usEnsureInfo(ctx, code)
	m := &market.USMeta
	out := &stockReadbar{Code: code, Kind: m.Kind, Name: info.Name, Market: m.ID, Currency: m.Currency,
		Tradable: info.Type != "index", unit: facts.UnitUSD, digits: 2}
	if !out.Tradable {
		out.unit = facts.UnitPoint // 指数是点数，不是美元
	}
	ectx, cancel := context.WithTimeout(ctx, 40*time.Second)
	_ = s.us.EnsureBars(ectx, code) // 补不上就用本地已有的；一根都没有时下面返回空读盘
	cancel()
	now := s.now()
	today := m.LocalDate(now)
	bars, err := job.USReadbarBars(ctx, s.store, code, m.LatestFinalDate(now))
	if err != nil {
		return nil, err
	}
	if len(bars) == 0 {
		return out, nil
	}
	last := bars[len(bars)-1]
	out.digits = m.PriceDigits(m.Kind, last.Close)
	pts := readbar.Series(bars, readbar.Options{})
	out.bars, out.points = bars, pts
	out.Reading = readbar.ReadAt(bars, pts, len(pts)-1, readbar.Options{})
	out.AsOf = last.Date
	if atr := out.Reading.Ind.ATR; atr != nil && out.Tradable {
		settings, _ := s.store.RiskMapSettings(ctx)
		rules := readbar.MarketRules{LotSize: m.LotSize, Digits: out.digits} // 美股没有涨跌停：LimitRate 为 0
		out.Risk = readbar.BuildRiskFor(last.Close, *atr, rules, settings.ForUS())
	}
	out.Pending = s.us.InRegularSession(ctx, now) && out.AsOf < today
	// 陈旧：最近一根早于最近一个已定稿开市日 5 个自然日以上（停牌或本地没同步）。
	if t, err := time.Parse(time.DateOnly, out.AsOf); err == nil {
		final, _ := time.Parse(time.DateOnly, m.LatestFinalDate(now))
		lastOpen := s.usPrevOpenDay(ctx, final.AddDate(0, 0, 1).Format(time.DateOnly)) // 不晚于定稿日的最近开市日
		if lf, err := time.Parse(time.DateOnly, lastOpen); err == nil && lf.Sub(t) > 5*24*time.Hour {
			out.Stale = true
		}
	}
	return out, nil
}
