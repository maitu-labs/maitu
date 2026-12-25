package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 同一截面只建一次；一个请求取消不影响还在等的；没人等时不停（改条件时旧请求先断、新请求后到），换了日期才停。
func TestScreenerHistorySharesOneBuild(t *testing.T) {
	s, h := &Server{}, &screenerHistory{}
	var builds atomic.Int32
	release, stopped := make(chan struct{}), make(chan string, 4)
	build := func(key string) func(context.Context) (historySection, error) {
		return func(ctx context.Context) (historySection, error) {
			builds.Add(1)
			select {
			case <-release:
				return historySection{asOf: key}, nil
			case <-ctx.Done():
				stopped <- key
				return historySection{}, ctx.Err()
			}
		}
	}
	type result struct {
		sec historySection
		err error
	}
	start := func(ctx context.Context, key string) chan result {
		ch := make(chan result, 1)
		go func() {
			sec, err := h.load(ctx, s, key, false, build(key))
			ch <- result{sec, err}
		}()
		return ch
	}
	waitFor := func(key string, waiters int) {
		t.Helper()
		for range 500 {
			h.mu.Lock()
			ok := h.cur != nil && h.cur.key == key && h.cur.waiters == waiters
			h.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("没等到 %s 有 %d 个请求在等", key, waiters)
	}
	ctxA, cancelA := context.WithCancel(t.Context())
	first := start(ctxA, "甲")
	waitFor("甲", 1)
	ctxB, cancelB := context.WithCancel(t.Context())
	second := start(ctxB, "甲")
	waitFor("甲", 2)
	cancelA()
	if r := <-first; !errors.Is(r.err, context.Canceled) {
		t.Fatalf("取消的请求应马上返回：%v", r.err)
	}
	cancelB()
	<-second
	waitFor("甲", 0)
	third := start(t.Context(), "甲") // 新条件的请求在旧请求都断开之后才到
	waitFor("甲", 1)
	if n := builds.Load(); n != 1 {
		t.Fatalf("同一截面应只建一次，实际 %d", n)
	}
	other := start(t.Context(), "乙") // 换日期：甲还有人等，不能停
	waitFor("乙", 1)
	select {
	case key := <-stopped:
		t.Fatalf("%s 还有人等就被停了", key)
	case <-time.After(50 * time.Millisecond):
	}
	ctxC, cancelC := context.WithCancel(t.Context())
	fourth := start(ctxC, "丙")
	waitFor("丙", 1)
	cancelC()
	<-fourth
	waitFor("丙", 0)
	last := start(t.Context(), "丁") // 丙没人等、又换了日期：停掉
	if key := <-stopped; key != "丙" {
		t.Fatalf("应停掉没人等的丙，停的是 %s", key)
	}
	close(release)
	for ch, want := range map[chan result]string{third: "甲", other: "乙", last: "丁"} {
		if r := <-ch; r.err != nil || r.sec.asOf != want {
			t.Fatalf("%s：%+v %v", want, r.sec, r.err)
		}
	}
	n := builds.Load()
	if r := <-start(t.Context(), "丁"); r.err != nil || builds.Load() != n {
		t.Fatal("建好的截面应直接用")
	}
	if _, err := h.load(t.Context(), s, "丁", true, build("丁")); err != nil || builds.Load() != n+1 {
		t.Fatal("要求重算时应重建")
	}
	if _, err := h.load(t.Context(), s, "戊", false, func(context.Context) (historySection, error) { return historySection{}, errors.New("读库失败") }); err == nil {
		t.Fatal("构建失败应返回原因")
	}
	if r := <-start(t.Context(), "戊"); r.err != nil {
		t.Fatalf("失败的结果不能留着：%v", r.err)
	}
}

// 同一历史日改条件、改排序复用截面和行业分位，结果与每次重建一样；数据或行业归属变了就不再用旧的。
func TestScreenerHistoryReuseMatchesRebuild(t *testing.T) {
	_, st := newTestServerStore(t)
	ctx, now := t.Context(), time.Now()
	codes := []string{"600001", "600002", "600003", "600004", "600005", "000001"}
	for i, code := range codes {
		pe := float64(10 * (i + 1))
		if err := st.UpsertStockList(ctx, []ds.Stock{{Code: code, Kind: ds.KindStock}}, now); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{code: {{Date: "2026-10-29", Close: 9, Mult: 1}, {Date: "2026-10-30", Close: 10, Mult: 1},
			{Date: "2026-11-02", Close: 11, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{code: {{Date: "2026-10-30", PETTM: &pe}}}); err != nil {
			t.Fatal(err)
		}
	}
	boards := func(members []string, at int64) {
		t.Helper()
		if err := st.ReplaceBoardSync(ctx, store.BoardSyncResult{Boards: []store.Board{{Code: "880471", Name: "银行", Kind: store.BoardIndustry}},
			Members: map[string][]string{"880471": members}, SyncedBoards: []string{"880471"}, CompleteKinds: []string{store.BoardIndustry}, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	boards(codes[:5], now.UnixMilli())
	s := New(Options{}, st, nil, job.NewRunner(st, nil, market.CN, time.Now()))
	defer s.Close()
	get := func(query string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		s.screener(w, httptest.NewRequest(http.MethodGet, "http://localhost/api/screener?asOf=2026-10-30&"+query, nil))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s %v", query, w.Code, w.Body, err)
		}
		delete(out, "elapsedMs")
		return out
	}
	built := func() *historyBuild { return s.screenerHistory.cur }
	get("sort=pe")
	first, stats := built(), reflect.ValueOf(s.boardIndex.stats).Pointer()
	for _, q := range []string{"sort=pe&desc=0", "sort=industryPePct", "industryPePctMax=50", "exclude=880471", "peMax=30&sort=close"} {
		reused := get(q)
		if built() != first || reflect.ValueOf(s.boardIndex.stats).Pointer() != stats {
			t.Fatalf("%s：同一历史日不应重建截面或重算行业分位", q)
		}
		if reused["total"].(float64) == 0 {
			t.Fatalf("%s：没有命中，比不出差别", q)
		}
		if fresh := get(q + "&refresh=1"); !reflect.DeepEqual(reused, fresh) {
			t.Fatalf("%s：复用与重建不一致\n%v\n%v", q, reused, fresh)
		}
		first, stats = built(), reflect.ValueOf(s.boardIndex.stats).Pointer()
	}
	boards(codes[:4], now.UnixMilli()+1) // 行业少了一只，样本不足 5，分位应消失
	if out := get("industryPePctMax=100"); out["total"].(float64) != 0 || built() != first {
		t.Fatalf("行业归属变了应重算分位、不重建截面：%v", out["total"])
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": {{Date: "2026-10-30", Close: 12, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if out := get("q=600001"); out["items"].([]any)[0].(map[string]any)["close"].(float64) != 12 {
		t.Fatalf("数据变了应重建：%v", out["items"])
	}
	s.invalidateScreenerCache()
	if built() != nil {
		t.Fatal("作废缓存时历史截面也要清掉")
	}
}
