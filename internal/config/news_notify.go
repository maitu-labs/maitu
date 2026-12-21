package config

import "time"

// V11 分级通知偏好（方案 9.2，存于 app_config 的 news.notify）。
// 网页右下角悬浮通知（前端 NotificationCenter）与机器人推送（job.NewsPusher）共用这一套阈值：
// 前端 web/src/notifyRules.ts 的 notifyAllows 与这里的 Allows 必须保持同一口径（两边各有对应单测）。

// 阈值取值：0 不弹；1 ≥一般；2 ≥重要；3 仅紧急。
const (
	NotifyOff       = 0
	NotifyGeneral   = 1
	NotifyImportant = 2
	NotifyUrgent    = 3
)

// NewsNotifyKeys 是阈值矩阵的行：与我相关 + 6 个资讯分类（与 store.NewsCategories 一致）。
var NewsNotifyKeys = []string{"mine", "macro", "announcement", "industry", "overseas", "crypto", "market"}

type NewsNotify struct {
	// Thresholds 分类（或 mine）→ 阈值。nil 表示旧配置还没有 news.notify，由 Normalize 按 news.push 推导。
	Thresholds map[string]int `yaml:"thresholds" json:"thresholds"`
	// MineBoost 与我相关（自选、持仓）的资讯阈值降一级；nil 按默认开启。
	MineBoost *bool `yaml:"mine_boost" json:"mineBoost"`
	// PerMinute 全局每分钟最多弹出几条，超出合并成一条“另有 N 条”；0 = 不限制（v7 N1 起的默认值，只保留同一事件只弹一次）。
	PerMinute  int    `yaml:"per_minute" json:"perMinute"`
	QuietStart string `yaml:"quiet_start" json:"quietStart"`
	QuietEnd   string `yaml:"quiet_end" json:"quietEnd"`
}

func boolPtr(v bool) *bool { return &v }

// DefaultNewsNotify 是方案 9.2 / 原型的默认矩阵：与我相关 ≥一般，宏观与公告 ≥重要，行业、海外、市场仅紧急，加密不弹。
func DefaultNewsNotify() NewsNotify {
	return NewsNotify{
		Thresholds: map[string]int{"mine": NotifyGeneral, "macro": NotifyImportant, "announcement": NotifyImportant, "industry": NotifyUrgent, "overseas": NotifyUrgent, "crypto": NotifyOff, "market": NotifyUrgent},
		MineBoost:  boolPtr(true),
		PerMinute:  0,
	}
}

// DeriveNewsNotify 给还没有 news.notify 的旧配置生成通知偏好：
// 已开启机器人推送的用户保留原有口径（全局阈值套到每个分类、自选持仓阈值套到“与我相关”、不降级、静默时段沿用），
// 机器人推送行为不变；没开推送的用户用默认矩阵。
func DeriveNewsNotify(push NewsPush) NewsNotify {
	if !push.Enabled {
		return DefaultNewsNotify()
	}
	push = push.Normalized()
	n := NewsNotify{Thresholds: map[string]int{}, MineBoost: boolPtr(false), PerMinute: 0, QuietStart: push.QuietStart, QuietEnd: push.QuietEnd}
	for _, key := range NewsNotifyKeys {
		n.Thresholds[key] = push.MinImportance
	}
	n.Thresholds["mine"] = push.WatchedMinImportance
	return n
}

// Normalized 补全缺的行、把阈值夹到 0–3、每分钟上限夹到 0–10（0 = 不限制，也是默认值）。不校验时间格式（由 Config.Normalize 校验）。
func (n NewsNotify) Normalized() NewsNotify {
	def := DefaultNewsNotify()
	out := NewsNotify{Thresholds: make(map[string]int, len(NewsNotifyKeys)), MineBoost: n.MineBoost, PerMinute: n.PerMinute, QuietStart: n.QuietStart, QuietEnd: n.QuietEnd}
	for _, key := range NewsNotifyKeys {
		v, ok := n.Thresholds[key]
		if !ok {
			v = def.Thresholds[key]
		}
		out.Thresholds[key] = min(max(v, NotifyOff), NotifyUrgent)
	}
	if out.MineBoost == nil {
		out.MineBoost = boolPtr(true)
	}
	out.PerMinute = min(max(out.PerMinute, 0), 10)
	return out
}

// Allows 判定一条资讯是否达到弹出 / 推送阈值。
//   - 重要度 0（普通）永远不弹；
//   - 分类阈值：与我相关且开启降一级时，按“重要度 + 1”比较（一般级别也能弹）；
//   - “与我相关”行单独再判一次（按原始重要度）；任一满足即弹。
//
// 未知或空分类按“市场”处理。
func (n NewsNotify) Allows(category string, importance int, mine bool) bool {
	if importance <= 0 {
		return false
	}
	t, ok := n.Thresholds[category]
	if !ok {
		t = n.Thresholds["market"]
	}
	effective := importance
	if mine && n.MineBoost != nil && *n.MineBoost {
		effective++
	}
	if t > NotifyOff && effective >= t {
		return true
	}
	if mine {
		if m := n.Thresholds["mine"]; m > NotifyOff && importance >= m {
			return true
		}
	}
	return false
}

// Quiet 判断 now 是否处于免打扰时段（HH:MM，按北京时间，支持跨午夜；两项都填才生效）。
func (n NewsNotify) Quiet(now time.Time, loc *time.Location) bool {
	if n.QuietStart == "" || n.QuietEnd == "" || n.QuietStart == n.QuietEnd {
		return false
	}
	clock := now.In(loc).Format("15:04")
	if n.QuietStart < n.QuietEnd {
		return clock >= n.QuietStart && clock < n.QuietEnd
	}
	return clock >= n.QuietStart || clock < n.QuietEnd
}
