package pmarket

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// T3：插件配置里的密钥（同花顺 API Key 等）不能出现在安装 / 升级 / 回滚的响应、错误信息和插件页的最近错误里。
func TestInstalledRecordAndErrorsNeverCarrySecrets(t *testing.T) {
	const secret = "sk-test-0123456789abcdefSECRET"
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	rec := store.InstalledPluginRecord{ID: "dataset_source/ths-finance", SourceID: "official", Version: "0.1.1", Runtime: "binary",
		Command: []string{"/app/data/plugins/x/plugin"}, Enabled: true, Config: map[string]string{"api_key": secret, "rate_per_sec": "2"}}
	if err := st.SaveInstalledPlugin(ctx, rec, time.Now()); err != nil {
		t.Fatal(err)
	}

	// 响应里的安装记录：密钥打码（没有运行中的清单时每一项都按密钥处理），原记录不被改动。
	masked := MaskRecord(rec)
	raw, _ := json.Marshal(map[string]any{"ok": true, "installed": masked})
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "0123456789") {
		t.Fatalf("安装记录响应带出了密钥：%s", raw)
	}
	if !strings.HasPrefix(masked.Config["api_key"], "••••") {
		t.Fatalf("密钥应打码：%+v", masked.Config)
	}
	if rec.Config["api_key"] != secret {
		t.Fatal("MaskRecord 不能改原记录")
	}

	mgr := NewManager(st, t.TempDir(), func() *http.Client { return &http.Client{Timeout: time.Second} }, func() string { return "" })
	// 错误信息：原文与 URL 编码形式都要抹掉。
	for _, e := range []error{
		errors.New("新版本 0.1.2 没有通过检查：上游拒绝 key=" + secret),
		errors.New("GET https://example.invalid/api?k=" + url.QueryEscape(secret) + " 失败"),
	} {
		got := mgr.ScrubErr(ctx, rec.ID, e)
		if strings.Contains(got.Error(), secret) || strings.Contains(got.Error(), url.QueryEscape(secret)) {
			t.Fatalf("错误信息没有抹掉密钥：%v", got)
		}
	}
	if got := mgr.ScrubErr(ctx, "dataset_source/none", errors.New("x")); got.Error() != "x" {
		t.Fatalf("没有安装记录时原样返回：%v", got)
	}
	if mgr.ScrubErr(ctx, rec.ID, nil) != nil {
		t.Fatal("nil 原样返回")
	}

	// 插件页的“最近错误”（安装 / 升级 / 回滚失败的原因）同样抹掉。
	mgr.setLastErr(rec.ID, errors.New("健康检查失败：插件回显了 "+secret))
	if got := mgr.getLastErr(rec.ID); strings.Contains(got, secret) || got == "" {
		t.Fatalf("最近错误带出了密钥：%q", got)
	}
}
