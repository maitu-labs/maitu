package web

import (
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/quote"
)

// v7 W6（方案 5.1、D2）：持仓估值的共享算法。今日页“我的今天”的持仓盈亏和持仓页的盘中估值调同一份，
// 只在这里决定“一只持仓按什么价估值”；合计怎么算（缺报价时整组不出数，还是只含取到的部分）由调用方决定。

// holdingMark 是一只证券用于估值的价格。
type holdingMark struct {
	Price    float64 // 估值价；取不到为 0
	PreClose float64 // 昨收；取不到为 0
	Time     string  // 行情时间（北京时间 YYYY-MM-DD HH:MM:SS）；报价待核时为空
	// Suspect：报价待核（行情源价格不可信）。Price、PreClose 都是本地收盘，只够按收盘估市值，今日盈亏为 0；
	// 页面不显示现价与涨跌。
	Suspect bool
}

// holdingRefMaxAge：本地日线最后一根离今天超过这么多天（长期停牌、数据没同步）就不拿它核对实时价，与行情引擎的护栏一致。
const holdingRefMaxAge = 15 * 24 * time.Hour

// holdingRefClose 返回核对实时价用的本地参考收盘（不复权）：没有日线或太旧时返回 0（不核对，上市头几天的新股因此不会被误拦）。
func holdingRefClose(close float64, date string, now time.Time) float64 {
	at, err := time.ParseInLocation(time.DateOnly, date, ds.Shanghai)
	if !(close > 0) || err != nil || now.Sub(at) > holdingRefMaxAge {
		return 0
	}
	return close
}

// refClose 是“我的今天”核对实时价用的本地参考收盘：closes 前复权到最后一根，最后一个就是最后一根的不复权收盘。
func (b mydayBase) refClose(now time.Time) float64 {
	if len(b.closes) == 0 {
		return 0
	}
	return holdingRefClose(b.closes[len(b.closes)-1], b.lastDay, now)
}

// markHolding 按“实时报价 → 报价待核 → 全市场扫描”的顺序取一只证券的估值价。
// q、quoted 是实时报价（quoted=false 表示这只没取到），snap 是最近一轮全市场扫描（可为 nil），
// ref 是本地参考收盘（holdingRefClose，0 为不核对）。
//
// 护栏（方案 5.1 第 3 条）：行情引擎已经把错价标成待核；这里对所有来源（含没开引擎时的腾讯直取与全市场扫描）
// 再用 H1 的 quote.SanePrice 核对一次，不另写一套阈值。核对不过的按报价待核处理，估值价退回本地收盘。
func markHolding(q LiveQuote, quoted bool, snap *job.HomeMarketSnapshot, code string, ref float64) holdingMark {
	m := holdingMark{}
	switch {
	case quoted && q.Price > 0:
		m = holdingMark{Price: q.Price, PreClose: q.PreClose, Time: q.Time}
	case quoted && q.Suspect && q.PreClose > 0:
		return holdingMark{Price: q.PreClose, PreClose: q.PreClose, Suspect: true}
	case snap != nil:
		if hs, ok := snap.Stocks[code]; ok && hs.Price > 0 {
			m = holdingMark{Price: hs.Price, PreClose: hs.PreClose, Time: snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04:05")}
		}
	}
	if m.Price > 0 && ref > 0 {
		if fine, _ := quote.SanePrice(m.Price, m.PreClose, ref); !fine {
			return holdingMark{Price: ref, PreClose: ref, Suspect: true}
		}
	}
	return m
}

// amounts 返回 qty 股（份）按这个价的市值、今日盈亏（数量 ×（现价 − 昨收））与按昨收的市值；现价或昨收缺一个时 ok=false。
func (m holdingMark) amounts(qty float64) (value, dayPnL, prevValue float64, ok bool) {
	if !(m.Price > 0) || !(m.PreClose > 0) {
		return 0, 0, 0, false
	}
	return qty * m.Price, qty * (m.Price - m.PreClose), qty * m.PreClose, true
}
