package ext

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// v5 终审 P1-1：调用方取消（切页时浏览器取消请求）或调用方自己的期限到了，不算插件出错，不记 LastError；
// 插件真出错（超时、崩溃）照常记，之后正常应答即清空。
func TestLastErrorIgnoresCallerCancel(t *testing.T) {
	p, err := Load(helperSpec(t, `{"name":"cancel","kind":"stock_source","version":"1"}`, 5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Call(t.Context(), "probe", time.Duration(0), nil); err != nil {
		t.Fatalf("warm up: %v", err)
	}

	// 请求已经发给插件，调用方中途取消。
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.Call(ctx, "probe", 1100*time.Millisecond, nil) }()
	waitForProbeStarts(t, p, 1100*time.Millisecond, 1)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled call: %v", err)
	}
	if st := p.Status(); st.LastError != "" || st.LastErrorAt != "" {
		t.Fatalf("caller cancel recorded as plugin error: %+v", st)
	}

	// 调用方自己的期限比插件超时短：同样不记。
	short, cancelShort := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancelShort()
	if err := p.Call(short, "probe", 1200*time.Millisecond, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller deadline: %v", err)
	}
	if st := p.Status(); st.LastError != "" {
		t.Fatalf("caller deadline recorded as plugin error: %+v", st)
	}

	// 取消后照常可用（进程被结束后按需重启）。
	if err := p.Call(t.Context(), "probe", time.Duration(0), nil); err != nil {
		t.Fatalf("after cancel: %v", err)
	}
	if st := p.Status(); st.LastError != "" || !st.Running {
		t.Fatalf("status after cancel: %+v", st)
	}
}

func TestLastErrorRecordsPluginTimeoutAndClearsOnRecovery(t *testing.T) {
	p, err := Load(helperSpec(t, `{"name":"recover","kind":"stock_source","version":"1"}`, 300*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	// 插件自己超时（调用方没取消）：要记，并带时间。
	err = p.Call(t.Context(), "probe", time.Second, nil)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("want plugin timeout, got %v", err)
	}
	st := p.Status()
	if st.LastError == "" || st.LastErrorAt == "" {
		t.Fatalf("plugin timeout not recorded: %+v", st)
	}
	if _, perr := time.Parse(time.RFC3339, st.LastErrorAt); perr != nil {
		t.Fatalf("lastErrorAt %q: %v", st.LastErrorAt, perr)
	}

	// 之后正常应答：视为已恢复，清空。
	if err := p.Call(t.Context(), "probe", time.Duration(0), nil); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if st := p.Status(); st.LastError != "" || st.LastErrorAt != "" || !st.Running {
		t.Fatalf("not cleared after recovery: %+v", st)
	}

	// 插件返回业务错误也说明进程正常应答：先制造一次超时，再调一个插件不认识的方法。
	if err := p.Call(t.Context(), "probe", time.Second, nil); err == nil {
		t.Fatal("want plugin timeout")
	}
	if p.Status().LastError == "" {
		t.Fatal("second timeout not recorded")
	}
	var re *rpcError
	if err := p.Call(t.Context(), "no.such.method", nil, nil); !errors.As(err, &re) {
		t.Fatalf("want business error, got %v", err)
	}
	if st := p.Status(); st.LastError != "" {
		t.Fatalf("business reply should clear process error: %+v", st)
	}
}
