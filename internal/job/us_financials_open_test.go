package job

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

func (f *finFakeSource) symbols() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, strings.Split(c, "|")[1])
	}
	return out
}

// v8 G7 P2-2：按需补取——只排最近打开的 3 只、后打开的先取；同一只 10 分钟内不重复排；指数、ETF 不取；一轮里插件还在取时最多问 4 次。
func TestUSFinancialsEnsureOnOpen(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 0, 0, 0, ds.Shanghai) // 美股常规时段：也取
	f, src, st := newFinTest(t, &now)
	f.openGap = time.Millisecond
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return aaplRows(), nil }
	src.resp["MSFT"] = func() ([]ds.MarketFinancial, error) { return nil, ext.ErrUpstreamDown }

	// 先不让队列跑，看排了哪几只
	var run func(context.Context)
	hold := func(fn func(context.Context)) bool { run = fn; return true }
	for _, sym := range []string{"NIO", "JD", "MSFT", "AAPL"} {
		f.EnsureOnOpen(sym, "stock", hold)
	}
	f.EnsureOnOpen("AAPL", "stock", hold)
	f.EnsureOnOpen("QQQ", "etf", hold)
	f.EnsureOnOpen("SPX", "index", hold)
	if !slices.Equal(f.open.queue, []string{"JD", "MSFT", "AAPL"}) {
		t.Fatalf("只留最近打开的 3 只个股：%v", f.open.queue)
	}
	run(t.Context())
	got := src.symbols()
	if got[0] != "AAPL" || got[1] != "MSFT" || got[2] != "JD" || len(got) != 1+usFinOpenTries+1 {
		t.Fatalf("后打开的先取，还在取的最多问 %d 次：%v", usFinOpenTries, got)
	}
	if finState(t, st, "AAPL").Status != store.IntlFetchOK || finState(t, st, "JD").Status != store.IntlFetchNone || finState(t, st, "MSFT").Status != store.IntlFetchPending {
		t.Fatal("状态应写进同一张表")
	}
	if f.NeedsFetch(finState(t, st, "AAPL"), true) || !f.NeedsFetch(finState(t, st, "MSFT"), true) || !f.NeedsFetch(store.IntlFetchState{}, false) {
		t.Fatal("取到的 7 天内不再取；还在取的、没有记录的要取")
	}
	run = nil
	f.EnsureOnOpen("MSFT", "stock", hold)
	if run != nil {
		t.Fatal("同一只 10 分钟内不重复排")
	}
	now = now.Add(usFinOpenEvery)
	f.EnsureOnOpen("MSFT", "stock", hold)
	if run == nil {
		t.Fatal("10 分钟后可以再排")
	}
	// 没能启动后台时不占着队列
	run(t.Context())
	now = now.Add(usFinOpenEvery)
	f.EnsureOnOpen("MSFT", "stock", func(func(context.Context)) bool { return false })
	if f.open.busy {
		t.Fatal("后台没启动时应放开")
	}
}
