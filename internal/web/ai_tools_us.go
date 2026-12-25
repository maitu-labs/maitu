package web

// v7（12-21 主人反馈）：AI 副驾与 mt mcp 的美股、加密只读工具后端（get_us_security、get_us_market_overview、
// get_crypto_market_overview）。和其余工具一样只读：
//   - 美股名称只读清单（usInfos），不像看盘页那样向插件搜索补清单（usEnsureInfo 会写库）；
//   - 美股日线只读本地（store.IntlBars + adjustSplits），不像日 K 接口那样先补日线（EnsureBars 会落库）；
//   - 美股报价走 us.Quotes：插件报价的内存短缓存，不写库；
//   - 加密只读本地 1 小时 K 线与本地算的共振，不向交易所拉 K 线（加密 K 线接口会 FetchRange 落库）。
// 没装美股插件、没开加密时返回 available=false 与白话原因，不拿 A 股数据顶替。

import (
	"context"
	"math"
	"slices"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// usNotAvailable 是美股本地没有的数据项：工具结果里列出来，模型被问到时如实说“这项美股没有数据”。
var usNotAvailable = []string{"估值与历史分位（PE/PB）", "财报与分红", "资金流", "新闻与公告", "研报与互动问答", "筹码分布"}

const usNoPlugin = "没有安装（或已停用）美股插件，本地没有美股数据"

func (b aiToolBackend) USSecurity(ctx context.Context, code string) (any, error) {
	s := b.s
	if !s.usInstalled() {
		return map[string]any{"code": code, "available": false, "reason": usNoPlugin, "notAvailable": usNotAvailable}, nil
	}
	out := map[string]any{"code": code, "market": "美股", "currency": "USD", "notAvailable": usNotAvailable,
		"note": "日线日期是美东当地日期，按拆股前复权（分红不调价）；报价来自美股插件，非交易所授权数据"}
	if info := s.usInfos(ctx, []string{code})[code]; info.Name != "" || info.Type != "" {
		out["name"], out["type"] = safeSecName(info.Name), info.Type
		if en := safeSecName(info.NameEn); en != "" && en != out["name"] {
			out["nameEn"] = en
		}
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	quotes, _, err := s.us.Quotes(qctx, []string{code})
	cancel()
	if q, ok := quotes[code]; ok && q.Price > 0 {
		out["quote"] = usQuoteView(q)
	} else {
		out["quote"] = map[string]any{"available": false, "reason": usErrText(err, "插件没有返回 "+code+" 的报价（代码可能不存在或已退市）")}
	}
	from := s.now().AddDate(-1, -3, 0).Format(time.DateOnly)
	bars, err := s.store.IntlBars(ctx, job.USMarketID, code, from, "")
	if err != nil {
		return nil, err
	}
	if len(bars) == 0 {
		out["daily"] = map[string]any{"available": false, "reason": "本地还没有这只美股的日线（在美股看盘页打开它的日 K 后会补上）"}
	} else {
		actions, err := s.store.IntlActions(ctx, job.USMarketID, code)
		if err != nil {
			out["daily"] = map[string]any{"available": false, "reason": "公司行动读取失败，无法核对拆股复权"}
			return out, nil
		}
		bars, _ = adjustSplits(bars, actions)
		out["daily"] = usDailySummary(bars)
	}
	return out, nil
}

const usMissingPrev = "缺少昨收，涨跌不可用"

// 单股工具、大盘工具和页面事实共用报价状态与时间，避免把延迟报价称为实时。
func usQuoteStatus(q job.USQuote) (session, stamp string) {
	switch {
	case q.Session != "regular":
		session = "最近一次常规时段收盘"
	case q.Delayed:
		session = "常规时段"
	default:
		session = "常规时段实时"
	}
	if q.Delayed {
		session += "（延迟报价）"
	}
	if q.TS > 0 {
		stamp = time.UnixMilli(q.TS).In(ds.Shanghai).Format("2006-01-02 15:04:05") + "（北京时间）"
	}
	return
}

func addUSQuote(v map[string]any, q job.USQuote) {
	session, stamp := usQuoteStatus(q)
	v["price"], v["date"], v["session"] = q.Price, q.Date, session
	if q.PrevClose > 0 {
		v["changePct"] = q.Pct
	} else {
		v["changeUnavailable"] = usMissingPrev
	}
	if stamp != "" {
		v["time"] = stamp
	}
	if q.Delayed {
		v["delayed"] = true
	}
}

func usQuoteView(q job.USQuote) map[string]any {
	v := map[string]any{}
	addUSQuote(v, q)
	if q.PrevClose > 0 {
		v["change"] = q.Change
	}
	for k, x := range map[string]float64{"prevClose": q.PrevClose, "open": q.Open, "high": q.High, "low": q.Low, "volume": q.Volume} {
		if x > 0 {
			v[k] = x
		}
	}
	return v
}

// usDailySummary 把本地日线压成摘要（工具输出上限 6KB，不整段倒出来）：最近收盘、区间涨跌、均线位置、52 周高低、20 日均量、最近 5 根。
func usDailySummary(bars []store.IntlBar) map[string]any {
	last := bars[len(bars)-1]
	out := map[string]any{"lastDate": last.Date, "lastClose": last.Close, "bars": len(bars)}
	ret := map[string]float64{}
	for _, n := range []int{5, 20, 60, 250} {
		if len(bars) > n && bars[len(bars)-1-n].Close > 0 {
			ret[strconv.Itoa(n)+"d"] = round2(100 * (last.Close/bars[len(bars)-1-n].Close - 1))
		}
	}
	out["returnPct"] = ret
	ma := map[string]any{"baseDate": last.Date, "baseClose": last.Close}
	for _, n := range []int{20, 60, 200} {
		if len(bars) >= n {
			sum := 0.0
			for _, b := range bars[len(bars)-n:] {
				sum += b.Close
			}
			avg := sum / float64(n)
			ma["ma"+strconv.Itoa(n)] = map[string]float64{"value": round2(avg), "distPct": round2(100 * (last.Close/avg - 1))}
		}
	}
	out["movingAverages"] = ma
	window := bars[max(0, len(bars)-252):]
	hi, lo := math.Inf(-1), math.Inf(1)
	for _, b := range window {
		hi, lo = math.Max(hi, b.High), math.Min(lo, b.Low)
	}
	if lo > 0 && !math.IsInf(hi, 0) {
		out["range52w"] = map[string]float64{"high": hi, "low": lo, "fromHighPct": round2(100 * (last.Close/hi - 1))}
	}
	if len(bars) >= 20 {
		sum := 0.0
		for _, b := range bars[len(bars)-20:] {
			sum += b.Volume
		}
		out["avgVolume20"] = math.Round(sum / 20)
	}
	recent := []map[string]any{}
	for _, b := range bars[max(0, len(bars)-5):] {
		recent = append(recent, map[string]any{"date": b.Date, "open": b.Open, "high": b.High, "low": b.Low, "close": b.Close, "volume": b.Volume})
	}
	out["recent"] = recent
	return out
}

func (b aiToolBackend) USMarketOverview(ctx context.Context) (any, error) {
	s := b.s
	if !s.usInstalled() {
		return map[string]any{"available": false, "reason": usNoPlugin}, nil
	}
	// v7 跟进：结果在进程里缓存 15 秒（aiOverviewCache），连续几轮工具调用、几个人同时问只问插件一次。
	if v, ok := s.aiUSOverview.load(s.now()); ok {
		return v, nil
	}
	today := s.usToday(ctx)
	session := map[string]any{"date": today.Date, "open": today.Open, "trading": today.Trading}
	if today.OpenAt != "" {
		session["regularSession"] = today.OpenAt + " – " + today.CloseAt + "（北京时间）"
	}
	if today.Reason != "" {
		session["note"] = safeSecName(today.Reason)
	}
	lists := []struct {
		key, label string
		codes      []string
	}{
		{"index", "主要指数", job.USOvernightIndices},
		{"china", "热门中概股", job.USOvernightChina},
		{"etf", "常用 ETF", job.USOvernightETFs},
	}
	all := slices.Concat(job.USOvernightIndices, job.USOvernightChina, job.USOvernightETFs)
	qctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	quotes, _, qerr := s.us.Quotes(qctx, all)
	cancel()
	infos := s.usInfos(ctx, all)
	groups := []map[string]any{}
	total := 0
	from := s.now().AddDate(0, 0, -20).Format(time.DateOnly)
	for _, l := range lists {
		items := []map[string]any{}
		up, down := 0, 0
		for _, code := range l.codes {
			row := map[string]any{"code": code}
			if name := safeSecName(infos[code].Name); name != "" {
				row["name"] = name
			}
			if q, ok := quotes[code]; ok && q.Price > 0 {
				addUSQuote(row, q)
				row["source"] = "插件报价"
			} else if bars, err := s.store.IntlBars(ctx, job.USMarketID, code, from, ""); err == nil && len(bars) >= 2 {
				item, err := s.usCloseChange(ctx, code, bars)
				row["price"], row["date"], row["source"] = item.Close, item.Date, "本地日线收盘"
				if err != nil {
					row["changeUnavailable"] = "无法核对公司行动或昨收，涨跌不可用"
				} else {
					row["changePct"] = item.Pct
				}
			} else {
				continue
			}
			if p, ok := row["changePct"].(float64); ok {
				if p > 0 {
					up++
				} else if p < 0 {
					down++
				}
				row["changePct"] = round2(p)
			}
			items = append(items, row)
			total++
		}
		if len(items) == 0 {
			continue
		}
		g := map[string]any{"group": l.label, "items": items}
		if l.key == "china" {
			g["upDown"] = map[string]int{"up": up, "down": down}
		}
		groups = append(groups, g)
	}
	if total == 0 {
		return map[string]any{"available": false, "session": session, "reason": usErrText(qerr, "美股插件没有返回报价，本地也没有这些指数的日线")}, nil
	}
	out := map[string]any{"session": session, "groups": groups,
		"asOf": s.now().In(ds.Shanghai).Format("2006-01-02 15:04:05") + "（北京时间，取数时间；进程内缓存 15 秒）",
		"note": "价格单位：指数是点，个股与 ETF 是美元；日期是美东当地日期。这是美股的大盘背景，不要与 A 股温度计、沪深300 混用"}
	s.aiUSOverview.store(out, s.now())
	return out, nil
}

const cryptoCollectionOff = "加密行情采集已关闭，本地历史数据没有继续更新，请检查功能模块和采集设置"

func (b aiToolBackend) CryptoMarketOverview(ctx context.Context) (any, error) {
	s := b.s
	if !s.opt.Crypto.Configured() {
		return map[string]any{"available": false, "reason": "加密行情没有开启（设置里没有数据源或关注的交易对），本地没有加密数据"}, nil
	}
	if !s.opt.Modules.Crypto(ctx) {
		return map[string]any{"available": false, "reason": cryptoCollectionOff}, nil
	}
	symbols := s.opt.Crypto.Symbols()
	rows := []map[string]any{}
	up, down := 0, 0
	for _, symbol := range symbols[:min(len(symbols), 20)] {
		spot, ok := s.cryptoLocalSpot(ctx, symbol)
		if !ok {
			rows = append(rows, map[string]any{"symbol": symbol, "available": false, "reason": "本地还没有 1 小时 K 线"})
			continue
		}
		row := map[string]any{"symbol": symbol, "price": spot.price, "asOf": spot.at.In(ds.Shanghai).Format("2006-01-02 15:04") + "（北京时间）"}
		if spot.change24h != nil {
			row["change24hPct"] = round2(*spot.change24h)
			if *spot.change24h > 0 {
				up++
			} else if *spot.change24h < 0 {
				down++
			}
		}
		if spot.change7d != nil {
			row["change7dPct"] = round2(*spot.change7d)
		}
		rows = append(rows, row)
	}
	out := map[string]any{"pairs": rows, "upDown24h": map[string]int{"up": up, "down": down},
		"note": "价格来自本地 1 小时 K 线（每根收盘后更新），24 小时、7 日涨跌按 1 小时收盘算。这是加密市场的背景，不要与 A 股大盘混用"}
	lead := ""
	if slices.Contains(symbols, "BTCUSDT") {
		lead = "BTCUSDT"
	} else if len(symbols) > 0 {
		lead = symbols[0]
	}
	if lead != "" {
		if r, err := job.LoadCryptoResonance(ctx, s.store, lead, s.now()); err == nil && r.Ready > 0 {
			out["trendResonance"] = map[string]any{"symbol": lead, "up": r.Up, "down": r.Down, "ready": r.Ready, "periods": r.Periods}
		}
	}
	return out, nil
}
