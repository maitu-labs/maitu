// Package facts 是 AI 解读的“事实包”与引用核对器（v4 P2，方案 8.2、8.3）。
//
// 每个 AI 位置先由服务端组一份事实包：每条事实有编号（F1、F2…）、数值、单位、日期与来源。
// 规则版与 AI 版用同一份事实包；模型输出里的每个数字后面必须跟 [F#] 引用，
// Cite 把数字逐个和被引用事实比对（四舍五入、亿 / 万亿、% / 百分点换算），对不上的句子删除，
// 删除超过阈值整段作废，由调用方退回规则版。本包是纯函数，不读库、不联网。
package facts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// 规范单位。数值按单位本身的口径存：Unit=UnitPct 时 2.09 表示 2.09%（不是 0.0209）；
// Unit=UnitYuan 时 1.71e12 表示 1.71 万亿元。
const (
	UnitYuan     = "元"
	UnitUSD      = "美元" // 美股价格（不参与金额换算：核对时按数值比较）
	UnitWanYuan  = "万元"
	UnitYiYuan   = "亿元"
	UnitPct      = "%"   // 百分比数值（2.09 = 2.09%）
	UnitPP       = "百分点" // 百分点差值
	UnitCount    = "家"
	UnitShares   = "只"
	UnitTimes    = "次"
	UnitPoint    = "点"
	UnitMultiple = "倍"
	UnitNone     = ""
)

// Fact 是事实包里的一条事实。Text 用于没有数值的事实（如“领涨行业名称”），此时 Value 无意义。
type Fact struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit"`
	Text   string  `json:"text,omitempty"`
	AsOf   string  `json:"asOf,omitempty"`
	Source string  `json:"source,omitempty"`
}

// Numeric 报告这条事实是否带数值。
func (f Fact) Numeric() bool { return f.Text == "" }

// Display 返回给人看的原值（例如“1.71 万亿元”“+2.09%”“3,120 家”）。
func (f Fact) Display() string {
	if !f.Numeric() {
		return f.Text
	}
	switch f.Unit {
	case UnitYuan:
		return Money(f.Value)
	case UnitWanYuan:
		return Money(f.Value * 1e4)
	case UnitYiYuan:
		return Money(f.Value * 1e8)
	case UnitUSD:
		if math.Abs(f.Value) < 1 {
			return trimFloat(f.Value, 4) + " " + UnitUSD
		}
		return trimFloat(f.Value, 2) + " " + UnitUSD
	case UnitPct:
		return Pct(f.Value)
	case UnitPP:
		return Signed(f.Value, 2) + " 个百分点"
	case UnitCount, UnitShares, UnitTimes:
		return Count(f.Value) + " " + f.Unit
	case UnitNone:
		return trimFloat(f.Value, 2)
	default:
		return trimFloat(f.Value, 2) + " " + f.Unit
	}
}

// Pack 是一份事实包。Notes 是给模型与用户看的白话说明（数据缺口、盘前用上一交易日数据等），不参与数字核对。
type Pack struct {
	Kind    string   `json:"kind"`
	Subject string   `json:"subject"`
	AsOf    string   `json:"asOf,omitempty"`
	Facts   []Fact   `json:"facts"`
	Notes   []string `json:"notes,omitempty"`
	// External 是外部不可信文本（新闻、公告标题等）：进模型前由调用方包进不可信分隔块，不参与数字核对。
	External []string `json:"external,omitempty"`
	// Empty 为 true 表示数据还没准备好（例如全市场扫描未完成），调用方应显示 Reason 而不是拼规则句。
	Empty  bool   `json:"empty,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// NewPack 新建事实包。
func NewPack(kind, subject string) *Pack {
	return &Pack{Kind: kind, Subject: subject, Facts: []Fact{}}
}

// Add 追加一条数值事实并返回它的编号（F1、F2…）。非有限值不入包，返回空串。
func (p *Pack) Add(label string, value float64, unit, asOf, source string) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	id := fmt.Sprintf("F%d", len(p.Facts)+1)
	p.Facts = append(p.Facts, Fact{ID: id, Label: label, Value: value, Unit: unit, AsOf: asOf, Source: source})
	return id
}

// AddText 追加一条文本事实（无数值）并返回编号。
func (p *Pack) AddText(label, text, asOf, source string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	id := fmt.Sprintf("F%d", len(p.Facts)+1)
	p.Facts = append(p.Facts, Fact{ID: id, Label: label, Text: text, AsOf: asOf, Source: source})
	return id
}

// Note 追加一条说明。
func (p *Pack) Note(text string) {
	if text = strings.TrimSpace(text); text != "" {
		p.Notes = append(p.Notes, text)
	}
}

// Get 按编号取事实。
func (p *Pack) Get(id string) (Fact, bool) {
	for _, f := range p.Facts {
		if f.ID == id {
			return f, true
		}
	}
	return Fact{}, false
}

// Hash 是事实包的内容哈希（16 位十六进制），作为缓存键的一部分。
// 只看标签、数值、单位、文本与说明，不看 AsOf 与来源：收盘后扫描时间在变而数字不变时，缓存仍然命中。
func (p *Pack) Hash() string {
	type item struct {
		L string
		V string
		U string
		T string
	}
	items := make([]item, 0, len(p.Facts))
	for _, f := range p.Facts {
		items = append(items, item{L: f.Label, V: strconv.FormatFloat(f.Value, 'g', 10, 64), U: f.Unit, T: f.Text})
	}
	notes := append(append([]string(nil), p.Notes...), p.External...)
	sort.Strings(notes)
	raw, _ := json.Marshal(struct {
		K, S string
		I    []item
		N    []string
		E    bool
		R    string
	}{p.Kind, p.Subject, items, notes, p.Empty, p.Reason})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// Subset 返回只含给定编号的事实（保持原顺序），用于把“被引用的事实”快照存进缓存。
func (p *Pack) Subset(ids []string) []Fact {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := []Fact{}
	for _, f := range p.Facts {
		if want[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// ---- 格式化（规则模板与 Display 共用，输出能被 Cite 解析回原值）----

// Money 把金额（元）写成“1.71 万亿元”“461 亿元”“3,200 万元”“512 元”。
func Money(yuan float64) string {
	abs := math.Abs(yuan)
	sign := ""
	if yuan < 0 {
		sign = "−"
	}
	switch {
	case abs >= 1e12:
		return sign + trimFloat(abs/1e12, 2) + " 万亿元"
	case abs >= 1e8:
		if abs >= 1e10 {
			return sign + trimFloat(abs/1e8, 0) + " 亿元"
		}
		return sign + trimFloat(abs/1e8, 2) + " 亿元"
	case abs >= 1e4:
		return sign + Count(math.Round(abs/1e4)) + " 万元"
	default:
		return sign + trimFloat(abs, 2) + " 元"
	}
}

// Pct 把百分比数值写成带符号的“+2.09%”“−3.30%”。
func Pct(v float64) string { return Signed(v, 2) + "%" }

// Signed 写成带正负号的小数（负号用 U+2212）。
func Signed(v float64, decimals int) string {
	s := strconv.FormatFloat(math.Abs(v), 'f', decimals, 64)
	switch {
	case math.Abs(v) < 0.5*math.Pow10(-decimals):
		return strconv.FormatFloat(0, 'f', decimals, 64)
	case v > 0:
		return "+" + s
	default:
		return "−" + s
	}
}

// Count 把整数写成带千分位的“3,120”。
func Count(v float64) string {
	n := int64(math.Round(v))
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "−" + b.String()
	}
	return b.String()
}

func trimFloat(v float64, decimals int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
