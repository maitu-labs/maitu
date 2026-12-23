package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 行情库忙（连接全被占住、写事务没提交）时探活照样通过，而且很快返回。
func TestPingWhileBusy(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO analytical_migration(name) VALUES ('busy')`); err != nil {
		t.Fatal(err)
	}
	for range max(1, s.duckRead.Stats().MaxOpenConnections) - 1 {
		c, err := s.duckRead.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	began := time.Now()
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("库忙不等于坏：%v", err)
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("探活用了 %v", d)
	}
}

// 文件不见了、或内容不是数据库时探活必须失败，也不能顺手新建一个空库。
func TestPingReportsBrokenFile(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.db")
	if err := pingSQLiteFile(context.Background(), missing, time.Second); err == nil {
		t.Error("文件不存在时应报错")
	}
	if ok, _ := fileExists(missing); ok {
		t.Error("探活不应新建文件")
	}
	broken := filepath.Join(dir, "broken.db")
	if err := os.WriteFile(broken, []byte("这不是一个数据库文件，只是一段够长的文字，用来冒充损坏的文件头。这不是一个数据库文件。"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := pingSQLiteFile(context.Background(), broken, time.Second); err == nil {
		t.Error("文件损坏时应报错")
	}
	s := openTemp(t)
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("正常的库：%v", err)
	}
	s.path = broken
	if err := s.Ping(context.Background()); err == nil {
		t.Error("有一个库坏了，整体应报错")
	}
}

// 规定时间内没读完算忙，不算坏；文件不在仍然报错。
func TestPingTimeoutIsBusy(t *testing.T) {
	s := openTemp(t)
	if err := pingSQLiteFile(context.Background(), s.path, time.Nanosecond); err != nil {
		t.Errorf("超时应算忙：%v", err)
	}
	if err := pingSQLiteFile(context.Background(), s.path+".none", time.Nanosecond); err == nil {
		t.Error("文件不在时，再急也要报错")
	}
	if err := s.duck.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(context.Background()); err == nil {
		t.Error("连接已关闭时应报错")
	}
}
