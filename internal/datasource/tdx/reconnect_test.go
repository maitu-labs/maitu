package tdx

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"

	ds "market-thermometer/internal/datasource"
)

// fakeTDX 是假的通达信主站群：握手照常应答，证券清单请求按 drop 决定断开还是应答（深、沪各 600 只，一页取完）。
// 每个 gotdx 客户端会同时开 3 条连接，所以按“第几次清单请求”而不是“第几条连接”控制故障。
type fakeTDX struct {
	hosts []string

	mu    sync.Mutex
	drop  func(n int) bool // 第 n 次清单请求（从 1 数）是否直接断开
	huge  bool             // 断开前先发一个超过 gotdx 单帧上限的帧头（主站返回不压缩的清单页）
	lists int              // 收到的清单请求数
	conns map[net.Conn]bool
}

func newFakeTDX(t *testing.T, hosts int, drop func(n int) bool) *fakeTDX {
	t.Helper()
	f := &fakeTDX{drop: drop, conns: map[net.Conn]bool{}}
	for range hosts {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		f.hosts = append(f.hosts, ln.Addr().String())
		t.Cleanup(func() { _ = ln.Close(); f.closeConns() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				f.mu.Lock()
				f.conns[c] = true
				f.mu.Unlock()
				go f.serve(c)
			}
		}()
	}
	return f
}

// closeConns 从服务端断开现有的全部连接（模拟主站回收空闲连接）。
func (f *fakeTDX) closeConns() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		_ = c.Close()
	}
	f.conns = map[net.Conn]bool{}
}

func (f *fakeTDX) serve(c net.Conn) {
	defer c.Close()
	for {
		head := make([]byte, 12)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		body := make([]byte, int(binary.LittleEndian.Uint16(head[6:8]))-2)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		method := binary.LittleEndian.Uint16(head[10:12])
		reply := make([]byte, 200) // 握手应答，内容不校验
		if method == proto.KMSG_SECURITYLIST {
			f.mu.Lock()
			f.lists++
			drop := f.drop(f.lists)
			f.mu.Unlock()
			if drop {
				if f.huge {
					_ = binary.Write(c, binary.LittleEndian, proto.RespHeader{Method: method, ZipSize: 59202, UnZipSize: 59202})
				}
				return
			}
			reply = listReply(binary.LittleEndian.Uint16(body[0:2]), binary.LittleEndian.Uint32(body[2:6]))
		}
		var out bytes.Buffer
		_ = binary.Write(&out, binary.LittleEndian, proto.RespHeader{Method: method, ZipSize: uint16(len(reply)), UnZipSize: uint16(len(reply))})
		out.Write(reply)
		if _, err := c.Write(out.Bytes()); err != nil {
			return
		}
	}
}

func listReply(market uint16, start uint32) []byte {
	if start > 0 {
		return []byte{0, 0}
	}
	const n = 600
	out := binary.LittleEndian.AppendUint16(nil, n)
	for i := range n {
		row := make([]byte, 37) // 代码 6、量 2、名称 16、其余 13
		code := fmt.Sprintf("%06d", 1+i)
		if market == uint16(listMarketSH) {
			code = fmt.Sprintf("%06d", 600000+i)
		}
		copy(row, code)
		copy(row[8:], "N"+code)
		out = append(out, row...)
	}
	return out
}

func (f *fakeTDX) source() *Source {
	return &Source{hosts: f.hosts, conns: 4, now: time.Now, pool: make(chan idleClient, 4)}
}

func (f *fakeTDX) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

// drain 关掉池里的连接，停掉 gotdx 的后台补建。
func drain(s *Source) {
	for {
		select {
		case x := <-s.pool:
			_ = x.c.Disconnect()
		default:
			return
		}
	}
}

func TestListStocksReconnectsToAnotherHost(t *testing.T) {
	f := newFakeTDX(t, 2, func(n int) bool { return n == 1 })
	s := f.source()
	defer drain(s)
	list, err := s.ListStocks(context.Background())
	if err != nil || len(list) != 1200 {
		t.Fatalf("清单 %d 只，err=%v", len(list), err)
	}
	if names := s.TakeNames(); names["600000"] != "N600000" {
		t.Fatalf("名称没记下：%q", names["600000"])
	}
}

func TestListStocksSkipsHostWithOversizedFrame(t *testing.T) {
	f := newFakeTDX(t, 2, func(n int) bool { return n == 1 })
	f.huge = true
	s := f.source()
	defer drain(s)
	if list, err := s.ListStocks(context.Background()); err != nil || len(list) != 1200 {
		t.Fatalf("清单 %d 只，err=%v", len(list), err)
	}
}

func TestListStocksFailsAfterAllAttempts(t *testing.T) {
	f := newFakeTDX(t, 3, func(int) bool { return true })
	s := f.source()
	defer drain(s)
	_, err := s.ListStocks(context.Background())
	if err == nil || !strings.Contains(err.Error(), "EOF") || !strings.Contains(err.Error(), "试了 3 次") {
		t.Fatalf("err = %v", err)
	}
	// 不断言每次落在哪台：gotdx 会按延迟在后台换主站，本机上几台没有差别
	if n := f.requests(); n != listAttempts {
		t.Fatalf("清单请求了 %d 次，应为 %d 次", n, listAttempts)
	}
}

// 断开过的主站从候选里去掉；全部断开过时不再排除。
func TestDialAvoidsBrokenHosts(t *testing.T) {
	f := newFakeTDX(t, 2, func(int) bool { return false })
	s := f.source()
	for _, avoid := range []map[string]bool{{f.hosts[0]: true}, {f.hosts[0]: true, f.hosts[1]: true}} {
		c, err := s.dial(avoid)
		if err != nil {
			t.Fatal(err)
		}
		if len(avoid) == 1 && c.CurrentAddress() != f.hosts[1] {
			t.Errorf("连到了断开过的主站 %s", c.CurrentAddress())
		}
		_ = c.Disconnect()
	}
}

// 每天 17:32 的现场：自选同步归还的几条连接被主站一起断开，随后取清单。
func TestListStocksSurvivesServerClosedPool(t *testing.T) {
	f := newFakeTDX(t, 2, func(int) bool { return false })
	s := f.source()
	defer drain(s)
	for range 3 {
		c, err := s.dial(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Disconnect()
		s.release(c, nil)
	}
	f.closeConns()
	if list, err := s.ListStocks(context.Background()); err != nil || len(list) != 1200 {
		t.Fatalf("清单 %d 只，err=%v", len(list), err)
	}
}

func TestIdleClientsAreNotReused(t *testing.T) {
	f := newFakeTDX(t, 1, func(int) bool { return false })
	s := f.source()
	defer drain(s)
	old, err := s.dial(nil)
	if err != nil {
		t.Fatal(err)
	}
	s.pool <- idleClient{old, time.Now().Add(-ds.TDXMaxIdleReuse - time.Second)}
	c, err := s.client()
	if err != nil {
		t.Fatal(err)
	}
	if c == old {
		t.Fatal("闲置太久的连接不应复用")
	}
	s.release(c, nil)
	if again, err := s.client(); err != nil || again != c {
		t.Fatalf("刚归还的连接应当复用：err=%v", err)
	}
	s.release(c, nil)
}
