package job

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// prepSource 在 valSource（日线、股本、财报都有）外面包一层：记下日线请求，可以让它在答复几只之后挂住或报错。
type prepSource struct {
	*valSource
	mu      sync.Mutex
	froms   map[string][]string
	hangAt  int // 答复这么多只之后挂到 ctx 结束（0 为不挂）
	failing bool
	onHang  func()
}

func (p *prepSource) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	p.mu.Lock()
	n := 0
	for _, f := range p.froms {
		n += len(f)
	}
	hang, fail, hook := p.hangAt > 0 && n >= p.hangAt, p.failing, p.onHang
	if !hang {
		p.froms[code] = append(p.froms[code], from)
	}
	p.mu.Unlock()
	switch {
	case hang:
		if hook != nil {
			hook()
		}
		<-ctx.Done()
		return nil, ctx.Err()
	case fail:
		return nil, errors.New("timeout")
	}
	return p.valSource.Bars(ctx, code, from, to)
}

func (p *prepSource) requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, f := range p.froms {
		n += len(f)
	}
	return n
}

// newPrepRunner：两只股票，日线到 2024-11-01（周五），现在是当天收盘后；股本在取日线时顺带拿到。
func newPrepRunner(t *testing.T) (*Runner, *store.Store, *prepSource, *time.Time) {
	t.Helper()
	r, st, val := newValuationRunner(t)
	now := time.Date(2024, 11, 1, 20, 0, 0, 0, ds.Shanghai)
	r.now = func() time.Time { return now }
	src := &prepSource{valSource: val, froms: map[string][]string{}}
	val.collected = val.shares
	r.SetStocks([]ds.StockSource{src}, 2)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, now); err != nil {
		t.Fatal(err)
	}
	return r, st, src, &now
}

func prepPublished(t *testing.T, st *store.Store) ([]store.ScreenerRow, string, bool) {
	t.Helper()
	rows, day, ok, err := st.LoadPrepScreener(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows, day, ok
}

// 选股预备：每只股票取一页日线、当场算成一行，全部取完、估值算完才一次性发布；没发布之前什么也读不到。
// 正式的日线表和证券清单的日期一行不动，场内基金不取。
func TestScreenerPrepPublishesOnlyWhenComplete(t *testing.T) {
	r, st, src, now := newPrepRunner(t)
	ctx := r.withRuntime(t.Context())
	before, _ := st.StockBars(ctx, "600519", "")
	// 第一片：答复 1 只之后分片到时。还没取完：不发布
	src.hangAt = 1
	res := r.initScreenerPrep(ctx, 300*time.Millisecond, nil, *now)
	if !res.more || res.state != "done" {
		t.Fatalf("第一片应是“稍后继续”：%+v", res)
	}
	if _, _, ok := prepPublished(t, st); ok {
		t.Fatal("没取完之前不该发布任何东西")
	}
	// 第二片：接着这一轮取剩下的，算估值，发布
	src.mu.Lock()
	src.hangAt = 0
	src.mu.Unlock()
	res = r.initScreenerPrep(ctx, time.Minute, nil, *now)
	if res.state != "done" || res.more || !strings.Contains(res.detail, "2024-11-01") {
		t.Fatalf("第二片：%+v", res)
	}
	rows, day, ok := prepPublished(t, st)
	if !ok || day != "2024-11-01" || len(rows) != 2 {
		t.Fatalf("发布的截面：%+v %s %v", rows, day, ok)
	}
	for _, row := range rows {
		if row.Kind != ds.KindStock || row.Date != day || row.PETTM == nil && row.PB == nil || row.TotalMV == nil || row.DivYieldTTM != nil || row.PEPct5Y != nil {
			t.Fatalf("截面里的一行：%+v", row)
		}
	}
	from := now.AddDate(0, 0, -screenerPrepDays).Format(time.DateOnly)
	if got := src.froms; len(got["600519"]) != 1 || len(got["000001"]) != 1 || got["600519"][0] != from || len(got["510300"]) != 0 {
		t.Fatalf("每只股票只请求一次、从 %s 起，不取基金：%v", from, got)
	}
	// 正式数据没动
	stats, _ := st.StockStats(ctx)
	if after, _ := st.StockBars(ctx, "600519", ""); stats.WithBars != 0 || len(after) != len(before) {
		t.Fatalf("预备不该动正式数据：%+v，正式日线 %d → %d 根", stats, len(before), len(after))
	}
	if ext, _ := st.StockExt(ctx, "600519"); len(ext) > 0 && ext[len(ext)-1].TotalMV != nil {
		t.Fatalf("预备的估值不该写进正式的扩展表：%+v", ext[len(ext)-1])
	}
	if r.prep != nil {
		t.Fatal("发布后内存里的进度应清掉")
	}
}

// 中途过了收盘（截止日变了）：整份作废重来；重来两次还不够数（这里数据源没有新一天的日线）就放弃，不发布。
func TestScreenerPrepRestartsTwiceThenGivesUp(t *testing.T) {
	r, st, src, now := newPrepRunner(t)
	ctx := r.withRuntime(t.Context())
	src.hangAt = 1
	*now = time.Date(2024, 11, 4, 15, 20, 0, 0, ds.Shanghai) // 周一收盘前后、当天还没定稿：截止日是上周五 11-01
	if res := r.initScreenerPrep(ctx, 300*time.Millisecond, nil, *now); !res.more {
		t.Fatalf("第一片：%+v", res)
	}
	started := *now
	*now = time.Date(2024, 11, 4, 15, 40, 0, 0, ds.Shanghai) // 二十分钟后当天定稿：截止日变成 11-04
	src.mu.Lock()
	src.hangAt = 0
	src.mu.Unlock()
	// 截止日变了：之前取的 1 只作废、2 只按新的截止日重新取（第一次重来）；数据源没有 11-04 的日线，不够数，
	// 再整份重来一次（第二次重来）还是不够数；重来次数用完：放弃。
	for i := range 2 {
		if res := r.initScreenerPrep(ctx, time.Minute, nil, started); !res.more || !strings.Contains(res.detail, "作废重来") || r.prep == nil || len(r.prep.asked) != 0 {
			t.Fatalf("第 %d 次重来后不够数，应整份作废：%+v %+v", i+1, res, r.prep)
		}
	}
	res := r.initScreenerPrep(ctx, time.Minute, nil, started)
	if res.state != PhaseSkipped || !strings.Contains(res.detail, "已重来 2 次") || src.requests() != 5 {
		t.Fatalf("重来两次后应放弃：%+v，请求 %d 次", res, src.requests())
	}
	if _, _, ok := prepPublished(t, st); ok || r.prep != nil {
		t.Fatal("放弃时不该发布，内存里的进度应清掉")
	}
}

// 超过总时限、数据源取不到、已有一多半正式日线：都放弃或跳过，正式回填照常进行；被暂停打断的这一轮作废。
func TestScreenerPrepGivesUpInsteadOfBlockingBackfill(t *testing.T) {
	t.Run("超过 60 分钟", func(t *testing.T) {
		r, st, src, now := newPrepRunner(t)
		res := r.initScreenerPrep(r.withRuntime(t.Context()), time.Minute, nil, now.Add(-screenerPrepLimit-time.Minute))
		if _, _, ok := prepPublished(t, st); res.state != PhaseSkipped || src.requests() != 0 || ok {
			t.Fatalf("超时应直接放弃：%+v，请求 %d 次", res, src.requests())
		}
	})
	t.Run("数据源取不到", func(t *testing.T) {
		r, st, src, now := newPrepRunner(t)
		ctx := r.withRuntime(t.Context())
		src.failing = true
		for i := range 1 + screenerPrepRetries {
			if res := r.initScreenerPrep(ctx, time.Minute, nil, *now); !res.more {
				t.Fatalf("第 %d 次失败应作废重来：%+v", i+1, res)
			}
		}
		res := r.initScreenerPrep(ctx, time.Minute, nil, *now)
		if _, _, ok := prepPublished(t, st); res.state != PhaseSkipped || ok || r.prep != nil {
			t.Fatalf("重来两次都失败应放弃：%+v", res)
		}
	})
	t.Run("已有一多半正式日线", func(t *testing.T) {
		r, st, src, now := newPrepRunner(t)
		if err := st.SaveStockBars(t.Context(), "tdx", src.bars); err != nil { // 清单已在：登记最后日期
			t.Fatal(err)
		}
		if res := r.initScreenerPrep(r.withRuntime(t.Context()), time.Minute, nil, *now); res.state != PhaseSkipped || src.requests() != 0 {
			t.Fatalf("已有正式日线时不做预备：%+v", res)
		}
	})
	t.Run("被暂停打断", func(t *testing.T) {
		r, st, src, now := newPrepRunner(t)
		ctx, cancel := context.WithCancel(r.withRuntime(t.Context()))
		src.hangAt, src.onHang = 1, cancel
		res := r.initScreenerPrep(ctx, time.Minute, nil, *now)
		if _, _, ok := prepPublished(t, st); res.more || ok || r.prep == nil || len(r.prep.asked) != 0 || r.prep.tries != 1 {
			t.Fatalf("被打断：这一轮作废、记一次重来：%+v %+v", res, r.prep)
		}
	})
}
