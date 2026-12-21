package quote

import (
	"time"

	"github.com/bensema/gotdx/proto"
)

// HistoryMinutePoints 把通达信历史分时（gotdx GetHistoryMinuteTimeData，按日期取某天 240 个分钟点）换算成分时点。
// 口径（2026-12-21 实测，见 PR 说明）：
//   - 价格、均价与当日分时同一套单位换算（detailPrice / detailAvg），LOF、REIT 等三位小数基金不放大 10 倍；
//   - 个股、场内基金的量是手，换成股（× 100），与当日分时 MinutePoint.Vol 一致；
//   - 指数的“量”实测是成交额（万元）：分钟合计 × 1 万 = 当天日线成交额，这里换成元；
//     指数的“均价”字段不是均价（是不含加权的指数），一律置 0，前端据此不画均价线；
//   - 第 i 个点对应开盘后第 i 个交易分钟，时间标签用该分钟的结束时刻（09:31 … 15:00），与当日分时一致。
//
// suspended 为 true 表示这一天有 240 个点但全天没有成交（停牌：通达信返回前收价的平线、量全 0）。
func HistoryMinutePoints(k Key, date time.Time, raw []proto.HistoryMinuteTimeData) (points []MinutePoint, suspended bool) {
	n := min(len(raw), sessionMinutes)
	points = make([]MinutePoint, 0, n)
	var traded bool
	for i := range n {
		r := raw[i]
		end := minuteEnd(date, i+1)
		p := MinutePoint{I: i, T: end.Unix(), Label: end.Format("15:04"), Price: k.detailPrice(r.Price)}
		if k.Kind == KindIndex {
			p.Vol = float64(r.Vol) * 1e4
		} else {
			p.Avg = k.detailAvg(r.Avg)
			p.Vol = float64(r.Vol) * 100
		}
		if r.Vol > 0 {
			traded = true
		}
		points = append(points, p)
	}
	return points, n > 0 && !traded
}
