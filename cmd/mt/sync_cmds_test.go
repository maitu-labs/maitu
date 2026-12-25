package main

import (
	"slices"
	"strings"
	"testing"
)

// mt breadth -refetch：逐只写明标没标上；一只都没标上时调用方据此不开始同步。
func TestRefetchReport(t *testing.T) {
	codes := splitCodes(" 600519, ,999999,000001 ")
	if !slices.Equal(codes, []string{"600519", "999999", "000001"}) {
		t.Fatalf("拆代码：%q", codes)
	}
	report, n := refetchReport(codes, map[string]bool{"600519": true, "000001": true})
	lines := strings.Split(strings.TrimSpace(report), "\n")
	if n != 2 || len(lines) != 3 || !strings.HasPrefix(lines[0], "600519：已标记") || !strings.HasPrefix(lines[1], "999999：没有标记") || !strings.HasPrefix(lines[2], "000001：已标记") {
		t.Fatalf("标上 %d 只：\n%s", n, report)
	}
	if _, n := refetchReport([]string{"999999"}, map[string]bool{}); n != 0 {
		t.Fatalf("一只都没标上应为 0：%d", n)
	}
}
