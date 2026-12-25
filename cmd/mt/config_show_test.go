package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

func TestConfigShowMasksCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.HTTPProxy = "http://fixture:private-value@localhost"
	cfg.Plugins = []config.Plugin{{Config: map[string]string{"password": "private-value"}}}
	err = st.SaveAppConfig(t.Context(), cfg, "db", time.Now())
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(dir, "output")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	defer func() { os.Stdout = old }()
	os.Stdout = out
	err = cmdConfig([]string{"show", "-db", path})
	os.Stdout = old
	out.Close()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out.Name())
	if err != nil || strings.Contains(string(raw), "private-value") || !strings.Contains(string(raw), "aiApiKeySet=false") {
		t.Fatal("config show masking or status", err)
	}
}

func TestLegacyInvalidProxyDoesNotBlockPusher(t *testing.T) {
	a := &app{cfg: config.Default()}
	a.cfg.HTTPProxy = "localhost:bad"
	if _, err := a.newPusher(); err != nil {
		t.Fatal(err)
	}
}
