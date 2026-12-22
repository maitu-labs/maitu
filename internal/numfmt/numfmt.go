// Package numfmt 放给人看的数字写法（告警提示、风控拦截原因这类后端拼好的句子）。
package numfmt

import (
	"math"
	"strconv"
	"strings"
)

// Thousands 把数字写成带千分位的文本，保留 digits 位小数；digits 为 -1 时按原数的最短写法（1500.93 → 1,500.93，5.5 → 5.5）。
func Thousands(x float64, digits int) string {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return "—"
	}
	s := strconv.FormatFloat(x, 'f', digits, 64)
	sign := ""
	if s[0] == '-' {
		sign, s = "-", s[1:]
		if strings.Trim(s, "0.") == "" { // 舍入后是 0：不写“-0”
			sign = ""
		}
	}
	whole, frac, hasFrac := strings.Cut(s, ".")
	var b strings.Builder
	b.WriteString(sign)
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if hasFrac {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	return b.String()
}
