package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/doctor"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeDoctorProbes 替换真实上游探测（CI 没有外网），测试结束后恢复。
func fakeDoctorProbes(t *testing.T, probes ...doctor.Probe) {
	t.Helper()
	old := doctorProbeSet
	doctorProbeSet = func(*config.Config) []doctor.Probe { return probes }
	t.Cleanup(func() { doctorProbeSet = old })
}

func okProbe(name, host string) doctor.Probe {
	return doctor.Probe{Name: name, Host: host, Run: func(context.Context) (string, error) { return "1 行", nil }}
}

func newDoctorDB(t *testing.T, mutate func(*config.Config)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mt.db")
	st, err := storetest.Open(t, path, store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	if mutate != nil {
		mutate(cfg)
	}
	if err := st.SaveAppConfig(t.Context(), cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunDoctorNeverPrintsSecrets(t *testing.T) {
	const (
		proxyUser = "doctor-user"
		proxyPass = "doctor-pass-9f3b"
		aiKey     = "sk-doctor-secret-4e1c"
		envPass   = "env-pass-77aa"
	)
	db := newDoctorDB(t, func(cfg *config.Config) {
		cfg.HTTPProxy = "http://" + proxyUser + ":" + proxyPass + "@proxy.example.invalid:3128"
		cfg.News.Proxy = true
		cfg.AI.APIKey = aiKey
	})
	t.Setenv("HTTPS_PROXY", "http://someone:"+envPass+"@env-proxy.example.invalid:8080")
	fakeDoctorProbes(t, okProbe("东财 datacenter", "datacenter-web.eastmoney.com"))
	for _, args := range [][]string{{"-db", db, "-offline"}, {"-db", db, "-offline", "-json"}} {
		var out bytes.Buffer
		code, err := runDoctor(t.Context(), args, &out)
		if err != nil {
			t.Fatal(err)
		}
		text := out.String()
		for _, secret := range []string{proxyUser, proxyPass, aiKey, envPass, "someone"} {
			if strings.Contains(text, secret) {
				t.Fatalf("%v output leaks %q:\n%s", args, secret, text)
			}
		}
		if !strings.Contains(text, "proxy.example.invalid:3128") || !strings.Contains(text, "已隐藏") {
			t.Fatalf("%v output should show the proxy host with credentials hidden:\n%s", args, text)
		}
		if code != 0 {
			t.Fatalf("%v exit code = %d:\n%s", args, code, text)
		}
		if args[len(args)-1] == "-json" {
			var r doctor.Report
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatalf("-json stdout must be pure JSON: %v\n%s", err, text)
			}
			if !r.Healthy || r.Engine != store.AnalyticalEngine {
				t.Fatalf("report: %+v", r)
			}
		}
	}
}

func TestRunDoctorExitCodeReflectsProbeFailures(t *testing.T) {
	db := newDoctorDB(t, nil)
	fakeDoctorProbes(t,
		okProbe("东财 datacenter", "datacenter-web.eastmoney.com"),
		doctor.Probe{Name: "腾讯 K 线", Host: "web.ifzq.gtimg.cn", Run: func(context.Context) (string, error) {
			return "", &ds.HTTPError{Status: 501}
		}},
	)
	var out bytes.Buffer
	code, err := runDoctor(t.Context(), []string{"-db", db, "-timeout", "5s"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if code != 1 || !strings.Contains(out.String(), "HTTP 501") || !strings.Contains(out.String(), "退出码 1") {
		t.Fatalf("failing probe must give exit code 1 (got %d):\n%s", code, out.String())
	}

	fakeDoctorProbes(t, okProbe("东财 datacenter", "datacenter-web.eastmoney.com"), okProbe("腾讯 K 线", "web.ifzq.gtimg.cn"))
	out.Reset()
	code, err = runDoctor(t.Context(), []string{"-db", db}, &out)
	if err != nil || code != 0 {
		t.Fatalf("all probes ok must give exit code 0 (got %d, %v):\n%s", code, err, out.String())
	}
}

func TestRunDoctorDoesNotCreateMissingDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	fakeDoctorProbes(t)
	var out bytes.Buffer
	if _, err := runDoctor(t.Context(), []string{"-db", filepath.Join(dir, "mt.db"), "-offline"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("mt doctor must not create the data directory: %v", err)
	}
	if !strings.Contains(out.String(), "不存在") {
		t.Fatalf("missing database should be reported:\n%s", out.String())
	}
}

func TestDoctorProbesCoverFreeUpstreams(t *testing.T) {
	probes := doctorProbes(config.Default())
	hosts := map[string]bool{}
	for _, p := range probes {
		if p.Run == nil || p.Name == "" || p.Host == "" {
			t.Fatalf("incomplete probe: %+v", p)
		}
		hosts[p.Host] = true
	}
	for _, want := range []string{"datacenter-web.eastmoney.com", "web.ifzq.gtimg.cn", ds.TDXHealthHost, "www.csindex.com.cn", "www.cls.cn"} {
		if !hosts[want] {
			t.Fatalf("missing probe for %s: %v", want, hosts)
		}
	}
	for _, p := range probes {
		if strings.Contains(strings.ToLower(p.Name+p.Host), "stockdb") {
			t.Fatal("stockdb must not be probed")
		}
	}
}
