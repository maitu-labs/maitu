package tdx

import (
	"slices"
	"testing"
)

func TestScanHostsExcludesDisconnectedServer(t *testing.T) {
	hosts := []string{"a", "b", "c", "b"}
	if got := scanHosts(hosts, "b"); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("候选主站 %v", got)
	}
	if !slices.Equal(hosts, []string{"a", "b", "c", "b"}) {
		t.Fatalf("修改了共享主站列表 %v", hosts)
	}
}
