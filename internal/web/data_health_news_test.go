package web

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

type failingNewsSource struct{ name string }

func (f failingNewsSource) Name() string { return f.name }
func (f failingNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return nil, "", errors.New("HTTP 502")
}

// v7 W1：资讯源有失败时，数据健康那一行写出失败的源名和上次收到它的资讯的时间（以前只写“1 个资讯源最近一次拉取失败”）。
func TestNewsHealthNamesFailedSource(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ctx := context.Background()
	earlier := now.Add(-90 * time.Minute)
	if earlier.In(ds.Shanghai).Format(time.DateOnly) != now.In(ds.Shanghai).Format(time.DateOnly) {
		earlier = now.Add(-time.Minute) // 跨零点时仍是“今天”，只写时分
	}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "cls_telegraph:1", Source: "cls_telegraph", TS: earlier.UnixMilli(), FirstSeen: earlier.UnixMilli(), Title: "旧快讯", Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	fresh := ds.NewsItem{ID: "sina_724:1", Source: "sina_724", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "新快讯", Market: "cn"}
	news := job.NewNewsHub(st, []ds.NewsSource{countsCacheNewsSource{fresh}, failingNewsSource{"cls_telegraph"}, failingNewsSource{"jin10"}})
	_, _ = news.FetchOnce(ctx)
	srv := New(Options{News: news}, st, hub, job.NewRunner(st, hub, market.CN, now))
	d := srv.newsHealth(ctx, now)
	want := "财联社，上次收到 " + earlier.In(ds.Shanghai).Format("15:04")
	if !strings.Contains(d.Detail, want) || !strings.Contains(d.Detail, "金十，还没收到过") {
		t.Fatalf("失败的源要写名字和上次收到的时间：%q（想要含 %q）", d.Detail, want)
	}
	if !strings.HasPrefix(d.Detail, "2 / 3 个资讯源最近一次拉取失败") {
		t.Fatalf("半数以上失败仍是部分可用：%q", d.Detail)
	}
}
