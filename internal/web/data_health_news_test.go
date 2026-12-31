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
	"market-thermometer/internal/store/storetest"
)

type failingNewsSource struct{ name string }

func (f failingNewsSource) Name() string { return f.name }
func (f failingNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return nil, "", errors.New("HTTP 502")
}

// v7 W1：资讯源有失败时，数据健康那一行写出失败的源名和上次收到它的资讯的时间（以前只写“1 个资讯源最近一次拉取失败”）。
func TestNewsHealthNamesFailedSource(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 时钟固定在最近一个已经过去的北京时间中午，不用真实钟点的时分：90 分钟前和“现在”一定是同一天。
	// 以前用 time.Now()，北京时间 00:00–00:01 跑时 90 分钟前和 1 分钟前都落在前一天，上次收到的时间多出日期前缀而失败（12-22 00:00 CI 实例）。
	real := time.Now().In(ds.Shanghai)
	now := time.Date(real.Year(), real.Month(), real.Day(), 12, 0, 0, 0, ds.Shanghai)
	if now.After(real) {
		now = now.AddDate(0, 0, -1)
	}
	ctx := context.Background()
	earlier := now.Add(-90 * time.Minute)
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
	if !strings.Contains(d.Detail, "重试") || !strings.Contains(d.Detail, "90 分钟") {
		t.Fatalf("缺少上次更新距今多久与重试时间：%s", d.Detail)
	}
	// 不是今天收到的：写上月-日（第二天看同一份数据）
	next := srv.newsSourceLastSeen(ctx, "cls_telegraph", now.AddDate(0, 0, 1))
	if want := "财联社，上次收到 " + earlier.In(ds.Shanghai).Format("01-02 15:04"); !strings.HasPrefix(next, want) {
		t.Fatalf("不是今天收到的要带日期：%q（想要 %q）", next, want)
	}
}

func TestNewsHealthSingleFailureVisibleWithoutBanner(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	now := time.Now()
	fresh := ds.NewsItem{ID: "sina_724:1", Source: "sina_724", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "快讯", Market: "cn"}
	news := job.NewNewsHub(st, []ds.NewsSource{countsCacheNewsSource{fresh}, failingNewsSource{"coindesk_rss"}})
	_, _ = news.FetchOnce(ctx)
	srv := &Server{store: st, opt: Options{News: news}}
	d := srv.newsHealth(ctx, now)
	if d.Status != job.HealthPartial || !d.Minor || d.Fix != nil || !strings.Contains(d.Detail, "CoinDesk，还没收到过") {
		t.Fatalf("单个失败来源应列在数据健康异常表且不触发全局提醒：%+v", d)
	}
	news.Reconfigure([]ds.NewsSource{failingNewsSource{"coindesk_rss"}})
	d = srv.newsHealth(ctx, now.Add(24*time.Hour))
	if d.Status != job.HealthStale || d.Fix != nil || !strings.Contains(d.Detail, "CoinDesk") {
		t.Fatalf("资讯过期仍应保留失败源名称：%+v", d)
	}
}

type blockedNewsSource struct {
	name   string
	status int
}

func (s blockedNewsSource) Name() string { return s.name }
func (s blockedNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return nil, "", &ds.HTTPError{Status: s.status}
}

func TestNewsHealthAccessLimits(t *testing.T) {
	_, st := newTestServerStore(t)
	h := job.NewNewsHub(st, []ds.NewsSource{blockedNewsSource{"ths_724", 403}, blockedNewsSource{"coindesk_rss", 429}})
	_, _ = h.FetchOnce(t.Context())
	s := &Server{store: st, opt: Options{News: h}}
	d := s.newsHealth(t.Context(), time.Now())
	for _, msg := range []string{"同花顺", "拒绝访问", "CoinDesk", "限流", "重试", "设置", "资讯源", "关闭"} {
		if !strings.Contains(d.Detail+d.Recover, msg) {
			t.Errorf("缺少 %s：%s", msg, d.Detail)
		}
	}
	if d.Fix == nil || d.Fix.Action != "news.fetch" {
		t.Fatalf("只在本地退避时应允许手动重试：%+v", d.Fix)
	}
}

type newsWithRetryAfter struct{ blockedNewsSource }

func (s newsWithRetryAfter) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return nil, "", &ds.HTTPError{Status: s.status, RetryAfter: "1800"}
}

func TestNewsHealthHonorsRetryAfter(t *testing.T) {
	_, st := newTestServerStore(t)
	h := job.NewNewsHub(st, []ds.NewsSource{newsWithRetryAfter{blockedNewsSource{"coindesk_rss", 429}}})
	_, _ = h.FetchOnce(t.Context())
	s := &Server{store: st, opt: Options{News: h}}
	now := time.Now()
	if d := s.newsHealth(t.Context(), now); d.Fix != nil {
		t.Fatalf("来源要求等待时不提供重试按钮：%+v", d.Fix)
	}
	if d := s.newsHealth(t.Context(), now.Add(time.Hour)); d.Fix == nil {
		t.Fatal("等待结束应允许手动重试")
	}
}
