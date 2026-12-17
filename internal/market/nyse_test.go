package market

import (
	"sort"
	"strconv"
	"testing"
	"time"
)

// 2020–2027 年 NYSE 休市日与 13:00 提前收盘日。核对来源：全天休市另用标普 500 日线逐日核对过 2005-01-03 至 2026-12-14
// （PR #86）；2026–2027 年与 NYSE Group 2025 年发布的 2026–2028 节假日与提前收盘公告一致；2020–2025 年的提前收盘按规则推得。
var nyseOfficial = map[int]struct{ closed, early []string }{
	2020: {
		closed: []string{"2020-01-01", "2020-01-20", "2020-02-17", "2020-04-10", "2020-05-25", "2020-07-03", "2020-09-07", "2020-11-26", "2020-12-25"},
		early:  []string{"2020-11-27", "2020-12-24"},
	},
	2021: {
		closed: []string{"2021-01-01", "2021-01-18", "2021-02-15", "2021-04-02", "2021-05-31", "2021-07-05", "2021-09-06", "2021-11-25", "2021-12-24"},
		early:  []string{"2021-11-26"},
	},
	2022: { // 元旦逢周六不补休（2021-12-31 照常交易）；六月节首年
		closed: []string{"2022-01-17", "2022-02-21", "2022-04-15", "2022-05-30", "2022-06-20", "2022-07-04", "2022-09-05", "2022-11-24", "2022-12-26"},
		early:  []string{"2022-11-25"},
	},
	2023: {
		closed: []string{"2023-01-02", "2023-01-16", "2023-02-20", "2023-04-07", "2023-05-29", "2023-06-19", "2023-07-04", "2023-09-04", "2023-11-23", "2023-12-25"},
		early:  []string{"2023-07-03", "2023-11-24"},
	},
	2024: {
		closed: []string{"2024-01-01", "2024-01-15", "2024-02-19", "2024-03-29", "2024-05-27", "2024-06-19", "2024-07-04", "2024-09-02", "2024-11-28", "2024-12-25"},
		early:  []string{"2024-07-03", "2024-11-29", "2024-12-24"},
	},
	2025: { // 1 月 9 日卡特国丧日临时休市
		closed: []string{"2025-01-01", "2025-01-09", "2025-01-20", "2025-02-17", "2025-04-18", "2025-05-26", "2025-06-19", "2025-07-04", "2025-09-01", "2025-11-27", "2025-12-25"},
		early:  []string{"2025-07-03", "2025-11-28", "2025-12-24"},
	},
	2026: {
		closed: []string{"2026-01-01", "2026-01-19", "2026-02-16", "2026-04-03", "2026-05-25", "2026-06-19", "2026-07-03", "2026-09-07", "2026-11-26", "2026-12-25"},
		early:  []string{"2026-11-27", "2026-12-24"},
	},
	2027: { // 六月节逢周六提前到 6 月 18 日；圣诞逢周六提前到 12 月 24 日（23 日不提前收盘）
		closed: []string{"2027-01-01", "2027-01-18", "2027-02-15", "2027-03-26", "2027-05-31", "2027-06-18", "2027-07-05", "2027-09-06", "2027-11-25", "2027-12-24"},
		early:  []string{"2027-11-26"},
	},
}

func TestNYSECalendarMatchesOfficial2020To2027(t *testing.T) {
	for year := 2020; year <= 2027; year++ {
		want := nyseOfficial[year]
		days, err := NYSECalendar(strconv.Itoa(year)+"-01-01", strconv.Itoa(year)+"-12-31")
		if err != nil {
			t.Fatal(err)
		}
		var closed, early []string
		for _, d := range days {
			dt, _ := time.Parse(time.DateOnly, d.Date)
			if !d.Open && !weekend(dt) {
				closed = append(closed, d.Date)
			}
			if d.EarlyClose != "" {
				if d.EarlyClose != "13:00" {
					t.Fatalf("%s 提前收盘钟点 = %q，规则日历应为 13:00", d.Date, d.EarlyClose)
				}
				if !d.Open {
					t.Fatalf("%s 休市却标了提前收盘", d.Date)
				}
				early = append(early, d.Date)
			}
			if weekend(dt) && d.Open {
				t.Fatalf("%s 是周末却开市", d.Date)
			}
		}
		sort.Strings(closed)
		if !equalStrings(closed, want.closed) {
			t.Errorf("%d 休市日 = %v，官方 %v", year, closed, want.closed)
		}
		if !equalStrings(early, want.early) {
			t.Errorf("%d 提前收盘 = %v，官方 %v", year, early, want.early)
		}
	}
}

func TestNYSEDaySpotChecks(t *testing.T) {
	cases := []struct {
		date   string
		open   bool
		early  bool
		reason string
	}{
		{"2021-12-31", true, false, ""}, // 2022 元旦逢周六不补休
		{"2026-12-17", true, false, ""},
		{"2026-12-19", false, false, "周末"},
		{"2026-11-27", true, true, "感恩节次日"},
		{"2025-01-09", false, false, "卡特国丧日"},
		{"2021-06-18", true, false, ""}, // 六月节 2022 年起才休市
		{"2027-12-23", true, false, ""},
	}
	for _, c := range cases {
		d, err := NYSEDay(c.date)
		if err != nil {
			t.Fatal(err)
		}
		if d.Open != c.open || (d.EarlyClose != "") != c.early || d.Note != c.reason {
			t.Errorf("NYSEDay(%s) = %+v，想要 open=%v early=%v reason=%q", c.date, d, c.open, c.early, c.reason)
		}
	}
	if _, err := NYSEDay("2026-13-01"); err == nil {
		t.Fatal("非法日期应报错")
	}
	if _, err := NYSECalendar("2026-02-01", "2026-01-01"); err == nil {
		t.Fatal("倒序范围应报错")
	}
}

func TestEaster(t *testing.T) {
	want := map[int]string{2020: "2020-04-12", 2021: "2021-04-04", 2024: "2024-03-31", 2025: "2025-04-20", 2027: "2027-03-28", 2038: "2038-04-25"}
	for y, w := range want {
		if got := easter(y).Format(time.DateOnly); got != w {
			t.Errorf("easter(%d) = %s，想要 %s", y, got, w)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
