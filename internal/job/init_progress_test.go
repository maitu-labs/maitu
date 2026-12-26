package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ds "market-thermometer/internal/datasource"
)

// L14 演练第 6、16 条：首次回填分片执行，顶栏的进度不能每片重新计数（298/7862 变成 195/7498），
// 首页清单、选股页与顶栏要看到同一个进度。
func TestInitStocksProgressIsOverall(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, _ := newTestInitializer(t, &clock)
	src := &slowStockSource{fast: map[string]bool{"600001": true, "600002": true}}
	r.SetStocks([]ds.StockSource{src}, 1)
	in.Start(t.Context(), "测试")

	slice := func(blocked string, wantStart, wantEnd int) {
		t.Helper()
		ctx, id, err := r.begin(t.Context(), "init-stocks")
		if err != nil {
			t.Fatal(err)
		}
		var samples []*Status
		src.runSlice(t, ctx, r, blocked, func() { samples = append(samples, r.Current()) })
		final := r.finish(id, "done", "")
		if len(samples) != wantEnd-wantStart+1 || final.Done != wantEnd || final.Total != 4 {
			t.Fatalf("片内采样 %d 次，结束时 %d / %d", len(samples), final.Done, final.Total)
		}
		last := wantStart
		for i, cur := range samples {
			// 下一只开始时，消费端可能还没给上一只加一。
			if cur == nil || cur.planned == 0 || cur.Total != 4 || cur.Done < last ||
				cur.Done < wantStart+i-1 || cur.Done > wantStart+i {
				t.Fatalf("第 %d 次采样进度异常，上次 %d：%+v", i+1, last, cur)
			}
			last = cur.Done
		}
		if p := phaseState(in.Status(t.Context()), "stocks"); p.Done != wantEnd || p.Total != 4 {
			t.Fatalf("片与片之间的清单进度：%d / %d，应为 %d / 4", p.Done, p.Total, wantEnd)
		}
	}
	slice("600003", 0, 2)
	src.mu.Lock()
	src.fast["600003"] = true
	src.mu.Unlock()
	slice("600004", 2, 3) // 第二片从 2 开始，不是 0
}

// 剩余时间按本片处理的速度估，不能被之前已有的数量带快；清单与任务是同一个数。
func TestStockProgressSharesTaskEstimate(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, _ := newTestInitializer(t, &clock)
	in.Start(t.Context(), "测试")
	_, id, err := r.begin(t.Context(), "init-stocks")
	if err != nil {
		t.Fatal(err)
	}
	r.update(func(s *Status) { s.Phase, s.Total, s.Done, s.planned = "stocks", 1000, 600, 400 })
	clock = clock.Add(100 * time.Second)
	r.update(func(s *Status) { s.Done, s.processed = 700, 100 })
	if cur := r.Current(); cur.EtaSec != 300 {
		t.Fatalf("100 秒处理 100 只、还剩 300 只：估 %d 秒，应为 300", cur.EtaSec)
	}
	st := in.Status(t.Context())
	if p := phaseState(st, "stocks"); p.Done != 700 || p.Total != 1000 || st.EtaSec != 300 {
		t.Fatalf("清单与任务要一致：%+v %d", p, st.EtaSec)
	}
	r.finish(id, "done", "")
	if st := in.Status(t.Context()); st.EtaSec != 300 {
		t.Fatalf("两片之间沿用上一片的估计：%d", st.EtaSec)
	}
}

// 指数日线进初始化（第 7 条）：境内取全就算完成；只差海外时写明之后会再试，不拖住后面的阶段；境内没取全要重试。
func TestInitIndicesPhase(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	run := func(fail func(global bool) bool) (res phaseResult, cn, global int) {
		synctest.Test(t, func(t *testing.T) { // 每次请求之间有间隔，用虚拟时钟跑
			w := &IndexWarmup{runner: r, load: func(_ context.Context, code, _, _ string, _ bool) ([]ds.IndexDailyBar, error) {
				def, _ := ds.LookupStrategyIndex(code)
				if def.Global != nil {
					global++
				} else {
					cn++
				}
				if fail(def.Global != nil) {
					return nil, errors.New("offline")
				}
				return []ds.IndexDailyBar{{Date: "2026-12-10"}}, nil
			}}
			res = r.warmIndices(t.Context(), w)
		})
		return res, cn, global
	}
	if res, cn, global := run(func(bool) bool { return false }); res.state != "done" || cn != len(ds.MajorIndices) || global != len(ds.GlobalMarkets) {
		t.Fatalf("都取到：%+v 境内 %d 海外 %d", res, cn, global)
	}
	if res, _, _ := run(func(global bool) bool { return global }); res.state != "done" || !strings.Contains(res.detail, "自动再试") {
		t.Fatalf("只差海外：%+v", res)
	}
	if res, _, _ := run(func(global bool) bool { return !global }); res.state != "partial" {
		t.Fatalf("境内没取全要重试：%+v", res)
	}
}
