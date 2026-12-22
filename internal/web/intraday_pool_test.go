package web

import (
	"testing"
	"time"

	"github.com/bensema/gotdx"

	ds "market-thermometer/internal/datasource"
)

// 看盘页隔一分多钟再点一只股票：闲置太久的连接已被主站断开，不能再用。
func TestIntradayPoolDropsStaleConnections(t *testing.T) {
	now := time.Now()
	p := newTDXIntradayPool()
	defer p.close()
	stale, older, latest := gotdx.New(), gotdx.New(), gotdx.New()
	p.idle = []idleIntraday{{stale, now.Add(-ds.TDXMaxIdleReuse - time.Second)}, {older, now.Add(-20 * time.Second)}, {latest, now.Add(-time.Second)}}
	if c := p.takeIdle(now); c != latest {
		t.Fatal("应当先用最近归还的连接")
	}
	if len(p.idle) != 1 || p.idle[0].c != older {
		t.Fatalf("闲置太久的应当丢掉，还剩 %d 条", len(p.idle))
	}
	if c := p.takeIdle(now.Add(ds.TDXMaxIdleReuse)); c != nil || len(p.idle) != 0 {
		t.Fatal("全部过期时应当新建连接")
	}
}
