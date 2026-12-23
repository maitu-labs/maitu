package web

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/singleflight"
)

var errShuttingDown = errors.New("服务正在关闭")

// sharedLoad 让同一 key 的并发请求只执行一次 fn（singleflight），并且：
//   - fn 运行在与调用方解耦的上下文（WithoutCancel + timeout）中，首个请求被浏览器取消不会中断共享构建；
//   - 每个等待方都能通过自己的 ctx.Done() 提前返回，不再像持互斥锁扫库那样死等；
//   - fn 登记到程序的生命周期（Server.doBackground）：停机时取消它并等它退出再关库。否则关库时它还占着连接，
//     行情库的 -wal 来不及并回主文件，每次停机都留在磁盘上。
func sharedLoad[T any](ctx context.Context, s *Server, g *singleflight.Group, key string, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	ch := g.DoChan(key, func() (any, error) {
		var v T
		err := errShuttingDown
		s.doBackground(func(life context.Context) {
			buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
			defer cancel()
			defer context.AfterFunc(life, cancel)()
			v, err = fn(buildCtx)
		})
		return v, err
	})
	var zero T
	select {
	case res := <-ch:
		if res.Err != nil {
			return zero, res.Err
		}
		return res.Val.(T), nil
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
