package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
)

func TestWriteInternalDiskFull(t *testing.T) {
	// 两种引擎都把选股收藏等个人数据写入 SQLite。限制页数，触发真实的 SQLITE_FULL。
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, full := db.Exec("PRAGMA max_page_count=1; CREATE TABLE x(a)")
	if full == nil {
		t.Fatal("未触发磁盘满")
	}
	for _, cause := range []error{full, syscall.ENOSPC} {
		for _, code := range []int{http.StatusInternalServerError, http.StatusBadRequest} {
			w := httptest.NewRecorder()
			writeInternal(w, code, fmt.Errorf("save /private/data: %w", cause))
			body := w.Body.String()
			if w.Code != http.StatusInsufficientStorage || !strings.Contains(body, "磁盘空间不足，请释放空间后再试") ||
				strings.Contains(body, "private") || strings.Contains(body, cause.Error()) || w.Header().Get("X-Request-ID") == "" {
				t.Errorf("status %d, body %s", w.Code, body)
			}
		}
	}
}

func TestWriteErrKeepsOperatorMessageAndWriteInternalMasks(t *testing.T) {
	manual := httptest.NewRecorder()
	writeErr(manual, http.StatusServiceUnavailable, "模型体检正在计算，请稍后重试")
	if !strings.Contains(manual.Body.String(), "模型体检正在计算，请稍后重试") || strings.Contains(manual.Body.String(), "internal server error") {
		t.Fatalf("manual error was masked: %s", manual.Body)
	}

	internal := httptest.NewRecorder()
	writeInternal(internal, http.StatusInternalServerError, errors.New("sqlite secret path"))
	if !strings.Contains(internal.Body.String(), "internal server error") || strings.Contains(internal.Body.String(), "sqlite secret path") || internal.Header().Get("X-Request-ID") == "" {
		t.Fatalf("internal error was exposed: %s headers=%v", internal.Body, internal.Header())
	}
}
