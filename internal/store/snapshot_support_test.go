package store

import (
	"strings"
	"testing"
	"time"
)

// 普通版点导出、导入快照时，要说清楚需要哪个版本、怎么换，不出现内部用语。
func TestSnapshotUnsupportedMessage(t *testing.T) {
	st := openBoardsStore(t)
	if got := st.EngineStats().SnapshotSupported; got != SnapshotSupported {
		t.Fatalf("EngineStats: %v, want %v", got, SnapshotSupported)
	}
	if SnapshotSupported {
		t.Skip("DuckDB 版支持快照")
	}
	_, exportErr := st.ExportParquetSnapshot(t.Context(), "", time.Now())
	_, importErr := st.ImportParquetSnapshot(t.Context(), "x", time.Now())
	for _, err := range []error{exportErr, importErr} {
		if err == nil || !strings.Contains(err.Error(), "DuckDB 版") || !strings.Contains(err.Error(), ":latest-duckdb") || strings.Contains(err.Error(), "CGO") {
			t.Fatalf("message: %v", err)
		}
	}
}
