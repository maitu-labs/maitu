package job

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// ---- v4 P4：指数成分名单 ----

func TestIndexMemberSyncerFallbackAndSanity(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "idx.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	s := NewIndexMemberSyncer(st)
	s.logf = func(string, ...any) {}
	now := time.UnixMilli(1_800_000_000_000)
	s.SetNow(func() time.Time { return now })
	codes := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = itoa6(600000 + i)
		}
		return out
	}
	idx := CloudIndices[0] // 沪深300
	// 中证官网返回半截名单（不合理）→ 退到东财。
	s.SetFetchers(
		func(context.Context, string) ([]string, error) { return codes(12), nil },
		func(context.Context, string) ([]string, error) { return codes(300), nil },
	)
	if err := s.Refresh(ctx, idx); err != nil {
		t.Fatal(err)
	}
	set, meta, _ := st.IndexMembers(ctx, idx.Code)
	if len(set) != 300 || meta.Source != "eastmoney" {
		t.Fatalf("应退到东财：%d %+v", len(set), meta)
	}
	// 两个来源都失败：旧名单保留，原因写清。
	now = now.Add(8 * 24 * time.Hour)
	s.SetFetchers(
		func(context.Context, string) ([]string, error) { return nil, &ds.HTTPError{Status: 403} },
		func(context.Context, string) ([]string, error) { return nil, context.DeadlineExceeded },
	)
	if err := s.Refresh(ctx, idx); err == nil {
		t.Fatal("两个来源都失败应返回错误")
	}
	set, meta, _ = st.IndexMembers(ctx, idx.Code)
	if len(set) != 300 || !strings.Contains(meta.LastError, "中证官网：被限流") || !strings.Contains(meta.LastError, "东财数据中心：超时") {
		t.Fatalf("失败应保留旧名单并写原因：%d %+v", len(set), meta)
	}
	if IndexMembersDue(meta, now.Add(30*time.Minute)) || !IndexMembersDue(meta, now.Add(61*time.Minute)) {
		t.Fatal("失败后 1 小时内不重试，之后重试")
	}
	fresh := store.IndexMemberMeta{UpdatedAt: now.UnixMilli(), LastTry: now.UnixMilli()}
	if IndexMembersDue(fresh, now.Add(6*24*time.Hour)) || !IndexMembersDue(fresh, now.Add(7*24*time.Hour)) {
		t.Fatal("成功后每周刷新一次")
	}
	if !IndexMembersDue(store.IndexMemberMeta{}, now) {
		t.Fatal("从未取过应立即取")
	}
}
