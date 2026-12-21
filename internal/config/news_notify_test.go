package config

import (
	"testing"
	"time"
)

// 与 web/src/notifyRules.test.mjs 的用例一一对应：两边判定口径必须一致。
func TestNewsNotifyAllowsMatrix(t *testing.T) {
	n := DefaultNewsNotify()
	cases := []struct {
		category   string
		importance int
		mine       bool
		want       bool
	}{
		{"macro", 2, false, true},
		{"macro", 1, false, false},
		{"announcement", 2, false, true},
		{"industry", 2, false, false},
		{"industry", 3, false, true},
		{"industry", 2, true, true}, // 与我相关降一级
		{"overseas", 1, true, true}, // “与我相关”行 ≥一般
		{"crypto", 3, false, false},
		{"market", 3, false, true},
		{"", 3, false, true}, // 未知分类按市场
		{"macro", 0, true, false},
	}
	for _, c := range cases {
		if got := n.Allows(c.category, c.importance, c.mine); got != c.want {
			t.Errorf("Allows(%q,%d,%v)=%v want %v", c.category, c.importance, c.mine, got, c.want)
		}
	}
	off := false
	n.MineBoost = &off
	n.Thresholds["mine"] = NotifyOff
	if n.Allows("industry", 2, true) {
		t.Fatal("关闭降一级且“与我相关”不弹时，行业重要不应弹出")
	}
}

func TestNewsNotifyDeriveAndNormalize(t *testing.T) {
	if got := DeriveNewsNotify(NewsPush{}); got.Thresholds["macro"] != NotifyImportant || got.Thresholds["crypto"] != NotifyOff {
		t.Fatalf("未开推送应使用默认矩阵：%+v", got)
	}
	derived := DeriveNewsNotify(NewsPush{Enabled: true, MinImportance: 3, WatchedMinImportance: 2, QuietStart: "22:00", QuietEnd: "07:00"})
	if derived.Thresholds["macro"] != 3 || derived.Thresholds["mine"] != 2 || *derived.MineBoost || derived.QuietStart != "22:00" {
		t.Fatalf("已开推送应保留原口径：%+v", derived)
	}
	norm := NewsNotify{Thresholds: map[string]int{"macro": 9, "industry": -1}, PerMinute: 99}.Normalized()
	if norm.Thresholds["macro"] != 3 || norm.Thresholds["industry"] != 0 || norm.Thresholds["announcement"] != 2 || norm.PerMinute != 10 || !*norm.MineBoost {
		t.Fatalf("normalized=%+v", norm)
	}
	// v7 N1：0 = 不限制（默认值），负数也按不限制，不再被改回 3。
	if DefaultNewsNotify().PerMinute != 0 || (NewsNotify{}).Normalized().PerMinute != 0 || (NewsNotify{PerMinute: -2}).Normalized().PerMinute != 0 || (NewsNotify{PerMinute: 3}).Normalized().PerMinute != 3 {
		t.Fatal("perMinute 0 应表示不限制，且是默认值")
	}
	c := Default()
	c.News.Notify = NewsNotify{}
	c.News.Push = NewsPush{Enabled: true, MinImportance: 2, WatchedMinImportance: 1}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.News.Notify.Thresholds["industry"] != 2 || c.News.Notify.Thresholds["mine"] != 1 {
		t.Fatalf("旧配置缺 news.notify 时应按 news.push 推导：%+v", c.News.Notify)
	}
	c.News.Notify.QuietStart = "25:00"
	c.News.Notify.QuietEnd = "07:00"
	if err := c.Normalize(); err == nil {
		t.Fatal("非法免打扰时间应报错")
	}
}

func TestNewsNotifyQuiet(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(hm string) time.Time {
		v, _ := time.ParseInLocation("15:04", hm, loc)
		return v
	}
	n := NewsNotify{QuietStart: "22:00", QuietEnd: "08:00"}
	if !n.Quiet(at("23:30"), loc) || !n.Quiet(at("07:59"), loc) || n.Quiet(at("08:00"), loc) || n.Quiet(at("12:00"), loc) {
		t.Fatal("跨午夜免打扰判定错误")
	}
	n = NewsNotify{QuietStart: "12:00", QuietEnd: "13:00"}
	if !n.Quiet(at("12:30"), loc) || n.Quiet(at("13:00"), loc) {
		t.Fatal("当日免打扰判定错误")
	}
	if (NewsNotify{QuietStart: "12:00"}).Quiet(at("12:30"), loc) {
		t.Fatal("只填一项不生效")
	}
}
