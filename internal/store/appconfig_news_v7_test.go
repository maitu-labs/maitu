package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
)

// v7 N1：已存配置里的旧默认值 3 一次性迁移为 0（不限制），其他值不动；迁移只做一次，之后手动选 3 不会被改回。
func TestMigrateNewsPerMinuteV7(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cfg.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:9999"
	cfg.News.Notify.PerMinute = 3
	if err := st.SaveAppConfig(ctx, cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	// 模拟“升级前的库”：还没有迁移标记。
	if err := st.SetSetting(ctx, newsPerMinuteV7Key, ""); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = Open(path) // 启动时执行迁移
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, _, _, ok, err := st.LoadAppConfig(ctx)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if got.News.Notify.PerMinute != 0 || got.Listen != "127.0.0.1:9999" {
		t.Fatalf("旧默认 3 应迁移为 0 且其余配置不变：perMinute=%d listen=%q", got.News.Notify.PerMinute, got.Listen)
	}
	if done, _ := st.Setting(ctx, newsPerMinuteV7Key); done != "1" {
		t.Fatalf("迁移后应记标记，got %q", done)
	}
	// 迁移之后再手动选 3：不会被改回。
	got.News.Notify.PerMinute = 3
	if err := st.SaveAppConfig(ctx, got, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateNewsPerMinuteV7(); err != nil {
		t.Fatal(err)
	}
	again, _, _, _, _ := st.LoadAppConfig(ctx)
	if again.News.Notify.PerMinute != 3 {
		t.Fatalf("迁移只做一次：perMinute=%d", again.News.Notify.PerMinute)
	}
}

func TestMigrateNewsPerMinuteJSON(t *testing.T) {
	cases := []struct {
		raw     string
		changed bool
	}{
		{`{"news":{"notify":{"perMinute":3,"quietStart":""}},"big":9007199254740993}`, true},
		{`{"news":{"notify":{"perMinute":5}}}`, false},
		{`{"news":{"notify":{"perMinute":0}}}`, false},
		{`{"news":{"notify":{}}}`, false},
		{`{"listen":"x"}`, false},
		{`not json`, false},
	}
	for _, c := range cases {
		out, changed := migrateNewsPerMinuteJSON(c.raw)
		if changed != c.changed {
			t.Fatalf("%s: changed=%v", c.raw, changed)
		}
		if !changed && out != c.raw {
			t.Fatalf("%s: 不迁移时应原样返回", c.raw)
		}
		if changed && (!strings.Contains(out, `"perMinute":0`) || !strings.Contains(out, `9007199254740993`)) {
			t.Fatalf("迁移后应只改 perMinute，大整数按原文保留：%s", out)
		}
	}
}
