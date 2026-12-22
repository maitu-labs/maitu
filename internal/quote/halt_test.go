package quote

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 2026-12-22 收盘后腾讯原文（截到第 41 个字段）：百傲化学停牌（字段 40 为 S），中航成飞正常交易。
const (
	haltedLine = `v_sh603360="1~百傲化学~603360~13.13~13.13~0.00~0~0~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~0.00~0~~20261222161444~0.00~0.00~0.00~0.00~13.13/0/0~0~0~0.00~66.68~S~0.00";`
	tradedLine = `v_sz302132="51~中航成飞~302132~53.35~54.07~54.08~53115~23753~29361~53.34~50~53.33~6~53.32~20~53.31~5~53.30~56~53.35~172~53.36~89~53.37~16~53.38~111~53.39~57~~20261222161445~-0.72~-1.33~54.08~53.20~53.35/53115/283959405~53115~28396~0.91~66.69~~54.08";`
)

var baiao = Key{KindStock, "603360"}

func TestParseTencentHalted(t *testing.T) {
	lookup := map[string][]Key{"sh603360": {baiao}, "sz302132": {{KindStock, "302132"}}}
	out := ParseTencentBatch(haltedLine+"\n"+tradedLine, lookup, sh("16:20:00"))
	if q := out[baiao]; !q.Halted || q.Price != 13.13 {
		t.Fatalf("停牌股：%+v", q)
	}
	if q := out[Key{KindStock, "302132"}]; q.Halted || q.Price != 53.35 {
		t.Fatalf("正常交易的不能判成停牌：%+v", q)
	}
	// 没有停牌标记、只是今天还没有成交（冷门基金、集合竞价刚开始）：不算停牌。
	quiet := ParseTencentBatch(strings.Replace(haltedLine, "~S~", "~~", 1), lookup, sh("10:00:00"))
	if quiet[baiao].Halted {
		t.Fatal("零成交不等于停牌")
	}
}

// 通达信没有停牌标记：没有成交也没有盘口时向腾讯确认，下一轮推送带上“停牌”；复牌（有成交）立即取消；告警不拿停牌报价评估。
func TestEngineConfirmsHaltWithStampedSource(t *testing.T) {
	clock := &fakeClock{t: sh("10:00:00")}
	cold := Key{KindFund, "501099"}
	silent := func(k Key) Quote { return Quote{Kind: k.Kind, Code: k.Code, Price: 13.13, PreClose: 13.13} }
	halted := silent(baiao)
	halted.Halted = true
	tdx := &fakeSource{name: "tdx", clock: clock, board: map[Key]Quote{baiao: silent(baiao), cold: silent(cold)}}
	qq := &fakeSource{name: "tencent", stamped: true, clock: clock, board: map[Key]Quote{baiao: halted, cold: silent(cold)}}
	e := New(Options{Sources: []Source{tdx, qq}, Now: clock.now, Trading: func(time.Time) bool { return true }})
	defer e.Close()
	e.SetInterest([]Key{baiao, cold}, nil)
	round := func() {
		e.stepList(context.Background())
		for range 200 { // 等后台确认结束
			e.mu.Lock()
			busy := e.haltAsking
			e.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("停牌确认没有结束")
	}
	round()
	clock.set(sh("10:00:03"))
	round()
	q, _ := e.Latest(baiao)
	if !q.Halted || q.Feed != "live" {
		t.Fatalf("确认后应为停牌：%+v", q)
	}
	if _, _, _, ok := q.AlertSample(); ok {
		t.Fatal("停牌报价不参与告警评估")
	}
	if q, _ := e.Latest(cold); q.Halted {
		t.Fatal("冷门基金零成交不是停牌")
	}
	if qq.calls != 1 {
		t.Fatalf("一分钟内只问一次，问了 %d 次", qq.calls)
	}
	tdx.set(baiao, 101, 100)
	clock.set(sh("10:00:06"))
	round()
	if q, _ := e.Latest(baiao); q.Halted {
		t.Fatalf("有成交就不是停牌：%+v", q)
	}
}

// 没有持有的证券经 Quotes 取一次（自选超出推送名额的行）：也要带名称、是否交易时段与供数状态。
func TestQuotesAnnotatesUnheld(t *testing.T) {
	clock := &fakeClock{t: sh("10:00:00")}
	tdx := &fakeSource{name: "tdx", clock: clock}
	tdx.set(moutai, 101, 100)
	e := New(Options{Sources: []Source{tdx}, Now: clock.now, Trading: func(time.Time) bool { return true }})
	defer e.Close()
	got, err := e.Quotes(context.Background(), []Key{moutai}, time.Second)
	if err != nil || !got[moutai].Trading || got[moutai].Feed != "live" {
		t.Fatalf("got %+v err %v", got[moutai], err)
	}
}
