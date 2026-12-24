package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 整理超过等待时间就转到后台：页面能查到正在做、做完了；再点一次不会重复做；没做成时能看到原因，操作记录里也有。
func TestStorageCompactInBackground(t *testing.T) {
	real := compactWait
	compactWait = 50 * time.Millisecond
	defer func() { compactWait = real }()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	runner := job.NewRunner(st, hub, market.CN, time.Now())
	h := New(Options{PasswordHash: string(hash)}, st, hub, runner).Handler()
	cookies := testAdminCookies(t, h)
	call := func(method, path string) (int, compactStatus) {
		t.Helper()
		w := do(h, method, path, "", cookies, "http://mt.local")
		var out struct {
			Compact compactStatus `json:"compact"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Code, out.Compact
	}
	wait := func() compactStatus {
		t.Helper()
		for range 200 {
			if _, c := call("GET", "/api/storage"); c.State != "running" {
				return c
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("整理一直没有结束")
		return compactStatus{}
	}
	if _, c := call("GET", "/api/storage"); c.State != "" {
		t.Fatalf("还没整理过，状态应为空：%+v", c)
	}

	release := st.HoldDuckWriteLock() // 占住写锁，让整理停在半路
	if code, c := call("POST", "/api/storage/compact"); code != http.StatusAccepted || c.State != "running" || c.StartedAt == "" {
		t.Fatalf("应转到后台：%d %+v", code, c)
	}
	if code, c := call("POST", "/api/storage/compact"); code != http.StatusAccepted || c.State != "running" {
		t.Fatalf("正在做时再点一次：%d %+v", code, c)
	}
	release()
	if c := wait(); c.State != "done" || c.Report == nil || c.Report.Market == "" || c.FinishedAt == "" {
		t.Fatalf("做完后应能看到结果：%+v", c)
	}
	audits, err := st.RecentAudits(context.Background(), "storage.compact", 10)
	if err != nil || len(audits) != 1 {
		t.Fatalf("操作记录应有 1 条（重复点击不算）：%d %v", len(audits), err)
	}

	// 整理途中停机：后台任务被取消，状态与操作记录都写明没有做完
	release = st.HoldDuckWriteLock()
	if code, _ := call("POST", "/api/storage/compact"); code != http.StatusAccepted {
		t.Fatalf("第二次整理：%d", code)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- runner.Shutdown(context.Background()) }()
	for runner.Go(func(context.Context) {}) { // 等到已经开始停机
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	release()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if c := wait(); c.State != "failed" || !strings.Contains(c.Error, "没有做完") || c.Report != nil {
		t.Fatalf("没做成时应写明原因：%+v", c)
	}
	audits, err = st.RecentAudits(context.Background(), "storage.compact", 10)
	if err != nil || len(audits) != 2 {
		t.Fatalf("没做成也要有操作记录：%d %v", len(audits), err)
	}
}

func TestCompactErrorText(t *testing.T) {
	for want, err := range map[string]error{
		"还差 2.0 GB": &store.DiskSpaceError{Need: 5 << 30, Free: 3 << 30},
		"程序退出":      context.Canceled,
		"原因见程序日志":   errors.New("x"),
	} {
		if got := compactErrorText(err); !strings.Contains(got, want) {
			t.Errorf("%v → %q，应包含 %q", err, got, want)
		}
	}
}
