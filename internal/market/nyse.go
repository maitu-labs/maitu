package market

import (
	"fmt"
	"time"

	ds "market-thermometer/internal/datasource"
)

// Day 是某市场日历中的一天，与插件协议 market.calendar 的一天（ds.MarketDay）是同一个类型：
// 宿主规则日历、插件日历、market_calendar 表（store.MarketDay 内嵌它）共用一份口径。
//   - Date：交易所当地日期 YYYY-MM-DD（不换算成北京日期）；
//   - Open：是否开市；
//   - EarlyClose：提前收盘的当地钟点 HH:MM（美股规则日历为 "13:00"），正常收盘为空；
//   - Note：白话原因（节日名、提前收盘原因）。
type Day = ds.MarketDay

// NYSE 日历规则（NYSE Rule 7.2 与历年官方公告）：
//   - 元旦 1 月 1 日：逢周日顺延到周一；逢周六不补休（年末结算，前一个周五照常交易）。
//   - 马丁·路德·金日：1 月第三个周一；总统日：2 月第三个周一；阵亡将士纪念日：5 月最后一个周一；
//     劳动节：9 月第一个周一；感恩节：11 月第四个周四。
//   - 耶稣受难日：复活节前的周五。
//   - 六月节（2022 年起）、独立日、圣诞：逢周六提前到周五，逢周日顺延到周一。
//   - 13:00 提前收盘：独立日前一天（7 月 3 日为周一到周四时）、感恩节次日、平安夜（12 月 24 日为周一到周四时）。
//   - 临时休市（国丧日等）见 nyseSpecialClosures，按官方公告手动补。
// 按现行规则生成，单测逐日核对 2020–2027 年的官方日历；更早年份的提前收盘细节可能与当年公告不同，只作参考。

// nyseSpecialClosures 是规则之外的临时全天休市。
var nyseSpecialClosures = map[string]string{
	"2001-09-11": "9·11 事件休市", "2001-09-12": "9·11 事件休市", "2001-09-13": "9·11 事件休市", "2001-09-14": "9·11 事件休市",
	"2004-06-11": "里根国丧日",
	"2007-01-02": "福特国丧日",
	"2012-10-29": "飓风桑迪休市", "2012-10-30": "飓风桑迪休市",
	"2018-12-05": "老布什国丧日",
	"2025-01-09": "卡特国丧日",
}

func nthWeekday(year int, month time.Month, wd time.Weekday, n int) time.Time {
	d := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	for d.Weekday() != wd {
		d = d.AddDate(0, 0, 1)
	}
	return d.AddDate(0, 0, 7*(n-1))
}

func lastWeekday(year int, month time.Month, wd time.Weekday) time.Time {
	d := time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	for d.Weekday() != wd {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// easter 返回公历复活节（Anonymous Gregorian algorithm）。
func easter(year int) time.Time {
	a := year % 19
	b, c := year/100, year%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// observed 把落在周末的固定日期节日换到观察日：周六 → 周五，周日 → 周一。
func observed(d time.Time) time.Time {
	switch d.Weekday() {
	case time.Saturday:
		return d.AddDate(0, 0, -1)
	case time.Sunday:
		return d.AddDate(0, 0, 1)
	}
	return d
}

// nyseHolidays 返回某年的全天休市（规则内的节日，不含临时休市），键为日期。
func nyseHolidays(year int) map[string]string {
	out := map[string]string{}
	add := func(d time.Time, name string) {
		if d.Year() == year {
			out[d.Format(time.DateOnly)] = name
		}
	}
	// 元旦：周六不补休；周日顺延周一。
	if ny := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC); ny.Weekday() != time.Saturday {
		add(observed(ny), "元旦")
	}
	if year >= 1998 {
		add(nthWeekday(year, time.January, time.Monday, 3), "马丁·路德·金日")
	}
	add(nthWeekday(year, time.February, time.Monday, 3), "总统日")
	add(easter(year).AddDate(0, 0, -2), "耶稣受难日")
	add(lastWeekday(year, time.May, time.Monday), "阵亡将士纪念日")
	if year >= 2022 {
		add(observed(time.Date(year, time.June, 19, 0, 0, 0, 0, time.UTC)), "六月节")
	}
	add(observed(time.Date(year, time.July, 4, 0, 0, 0, 0, time.UTC)), "独立日")
	add(nthWeekday(year, time.September, time.Monday, 1), "劳动节")
	add(nthWeekday(year, time.November, time.Thursday, 4), "感恩节")
	add(observed(time.Date(year, time.December, 25, 0, 0, 0, 0, time.UTC)), "圣诞节")
	return out
}

// nyseEarlyCloses 返回某年的 13:00 提前收盘日。
func nyseEarlyCloses(year int) map[string]string {
	out := map[string]string{}
	if d := time.Date(year, time.July, 3, 0, 0, 0, 0, time.UTC); d.Weekday() >= time.Monday && d.Weekday() <= time.Thursday {
		out[d.Format(time.DateOnly)] = "独立日前一天"
	}
	out[nthWeekday(year, time.November, time.Thursday, 4).AddDate(0, 0, 1).Format(time.DateOnly)] = "感恩节次日"
	if d := time.Date(year, time.December, 24, 0, 0, 0, 0, time.UTC); d.Weekday() >= time.Monday && d.Weekday() <= time.Thursday {
		out[d.Format(time.DateOnly)] = "平安夜"
	}
	return out
}

// NYSEDay 按规则返回美东当地日期 date 的开市情况。
func NYSEDay(date string) (Day, error) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return Day{}, fmt.Errorf("market: 非法日期 %q", date)
	}
	return nyseDay(d, nyseHolidays(d.Year()), nyseEarlyCloses(d.Year())), nil
}

func nyseDay(d time.Time, holidays, early map[string]string) Day {
	key := d.Format(time.DateOnly)
	day := Day{Date: key, Open: true}
	switch {
	case weekend(d):
		day.Open, day.Note = false, "周末"
	case nyseSpecialClosures[key] != "":
		day.Open, day.Note = false, nyseSpecialClosures[key]
	case holidays[key] != "":
		day.Open, day.Note = false, holidays[key]
	case early[key] != "":
		day.EarlyClose, day.Note = USMeta.EarlyClose.String(), early[key]
	}
	return day
}

// NYSECalendar 生成 [from, to] 内每个自然日的 NYSE 日历（含周末与休市日）。最多 50 年。
func NYSECalendar(from, to string) ([]Day, error) {
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return nil, fmt.Errorf("market: 非法日期 %q", from)
	}
	end, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, fmt.Errorf("market: 非法日期 %q", to)
	}
	if end.Before(start) {
		return nil, fmt.Errorf("market: 结束日期 %s 早于开始日期 %s", to, from)
	}
	if end.Sub(start) > 50*366*24*time.Hour {
		return nil, fmt.Errorf("market: 日期范围过大")
	}
	var out []Day
	year := -1
	var holidays, early map[string]string
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Year() != year {
			year = d.Year()
			holidays, early = nyseHolidays(year), nyseEarlyCloses(year)
		}
		out = append(out, nyseDay(d, holidays, early))
	}
	return out, nil
}
