package ws

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDialAndEcho(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		defer nc.Close()
		br := bufio.NewReader(nc)
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		h := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + wsGUID))
		acc := base64.StdEncoding.EncodeToString(h[:])
		_, _ = io.WriteString(nc, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+acc+"\r\n\r\n")
		// 读一帧客户端消息（带掩码）
		var hdr [2]byte
		_, _ = io.ReadFull(br, hdr[:])
		n := int(hdr[1] & 0x7f)
		var mask [4]byte
		_, _ = io.ReadFull(br, mask[:])
		buf := make([]byte, n)
		_, _ = io.ReadFull(br, buf)
		for i := range buf {
			buf[i] ^= mask[i&3]
		}
		// 先发一条 Ping，再把消息不掩码回传
		_, _ = nc.Write([]byte{0x89, 0x00})
		reply := append([]byte("echo:"), buf...)
		_, _ = nc.Write(append([]byte{0x81, byte(len(reply))}, reply...))
		time.Sleep(50 * time.Millisecond)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws://"+ln.Addr().String()+"/test", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.WriteText([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	msg, err := c.ReadMessage(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(string(msg), "echo:hello") {
		t.Fatalf("got %q want echo:hello", string(msg))
	}
}

func TestProxyFirstHop(t *testing.T) {
	for _, scheme := range []string{"https", "http", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			wire := make(chan []byte, 1)
			go func() {
				nc, err := ln.Accept()
				if err != nil {
					wire <- nil
					return
				}
				defer nc.Close()
				br := bufio.NewReader(nc)
				b, _ := br.Peek(1)
				if len(b) > 0 && b[0] == 'C' {
					req, err := http.ReadRequest(br)
					if err == nil {
						wire <- []byte(req.Header.Get("Proxy-Authorization"))
						return
					}
				}
				wire <- b
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err = Dial(ctx, "ws://target/", scheme+"://user:p%40ss@"+ln.Addr().String())
			ln.Close()
			got := <-wire
			if err == nil {
				t.Fatal("unexpected success")
			}
			switch scheme {
			case "https":
				if len(got) == 0 || got[0] != 0x16 {
					t.Fatal("expected TLS ClientHello before CONNECT")
				}
			case "http":
				if string(got) != "Basic "+base64.StdEncoding.EncodeToString([]byte("user:p@ss")) {
					t.Fatal("bad escaped credentials")
				}
			default:
				if got != nil {
					t.Fatal("unexpected proxy connection")
				}
			}
		})
	}
}

type frameConn struct {
	net.Conn
	deadlines int
	closed    bool
}

func (c *frameConn) SetReadDeadline(time.Time) error { c.deadlines++; return nil }
func (c *frameConn) Close() error                    { c.closed = true; return nil }

func TestFragmentBounds(t *testing.T) {
	for name, frames := range map[string][]byte{
		"orphan":  {0x80, 0},
		"restart": {1, 0, 0x82, 0},
		"control": {1, 0, 0x0a, 0, 0x80, 0},
		// 第二段声明 16 MiB，不应读到载荷。
		"overflow": {1, 1, 'a', 0x80, 127, 0, 0, 0, 0, 1, 0, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			nc := &frameConn{}
			c := &Conn{netConn: nc, br: bufio.NewReader(bytes.NewReader(frames))}
			if _, err := c.ReadMessage(time.Second); err == nil || errors.Is(err, io.EOF) || !nc.closed {
				t.Fatalf("err=%v closed=%t", err, nc.closed)
			}
		})
	}
	nc := &frameConn{}
	c := &Conn{netConn: nc, br: bufio.NewReader(bytes.NewReader([]byte{1, 1, 'a', 0x8a, 0, 0x80, 1, 'b'}))}
	if msg, err := c.ReadMessage(time.Second); err != nil || string(msg) != "ab" || nc.deadlines != 1 {
		t.Fatalf("%s %v deadlines=%d", msg, err, nc.deadlines)
	}
}

func TestIdleControlRenewsOnlyBeforeFragment(t *testing.T) {
	nc := &frameConn{}
	// 前两次心跳各续一次，分片中的心跳不能再续。
	frames := []byte{0x8a, 0, 0x8a, 0, 1, 1, 'a', 0x8a, 0, 0x80, 1, 'b'}
	c := &Conn{netConn: nc, br: bufio.NewReader(bytes.NewReader(frames))}
	if msg, err := c.ReadMessage(time.Second); err != nil || string(msg) != "ab" || nc.deadlines != 3 {
		t.Fatalf("msg=%s err=%v deadlines=%d", msg, err, nc.deadlines)
	}
}
