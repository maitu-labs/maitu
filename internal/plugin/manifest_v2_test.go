package plugin

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestManifestV1Unchanged(t *testing.T) {
	raw := `{"name":"csv_source","kind":"metric_source","version":"0.1.0","metrics":[{"id":"user.csv_demo"}]}`
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if m.Protocol() != ProtocolV1 || !slices.Equal(m.Roles(), []Kind{KindMetric}) || m.Batch() != DefaultMaxBatch {
		t.Fatalf("v1 defaults: protocol=%d roles=%v batch=%d", m.Protocol(), m.Roles(), m.Batch())
	}
	// v2 字段都是 omitempty：v1 清单重新序列化后不多出任何字段。
	out, _ := json.Marshal(m)
	for _, key := range []string{"protocolVersion", "minHostVersion", "provides", "markets", "maxBatch", "maxConcurrency"} {
		if strings.Contains(string(out), key) {
			t.Errorf("v1 manifest JSON gained %q: %s", key, out)
		}
	}
}

func TestManifestV2Fields(t *testing.T) {
	raw := `{"name":"ths-finance","kind":"dataset_source","version":"0.1.0","protocolVersion":2,"minHostVersion":"1.9.0",
		"provides":["dataset_source","stock_source"],"markets":["CN"]}`
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Roles(), []Kind{KindDataset, KindStock}) || !m.HasRole(KindStock) || m.HasRole(KindMarket) || !m.HasMarket("CN") {
		t.Fatalf("roles %v markets %v", m.Roles(), m.Markets)
	}
	us := Manifest{Name: "us-market", Kind: KindMarket, Version: "0.1.0", ProtocolVersion: 2, Markets: []string{"US"}, MaxBatch: 200}
	if err := us.Validate(); err != nil || us.Batch() != 200 {
		t.Fatalf("us-market: %v batch=%d", err, us.Batch())
	}
}

func TestManifestV2Invalid(t *testing.T) {
	cases := []struct {
		m    Manifest
		want string
	}{
		{Manifest{ProtocolVersion: 3}, "最高支持 v2"},
		{Manifest{ProtocolVersion: -1}, "protocolVersion"},
		{Manifest{ProtocolVersion: 2, MinHostVersion: "latest"}, "minHostVersion"},
		{Manifest{Provides: []Kind{KindMetric, KindStock}}, "provides 需要 protocolVersion 2"},
		{Manifest{ProtocolVersion: 2, Provides: []Kind{KindStock}}, "须包含主类型"},
		{Manifest{ProtocolVersion: 2, Provides: []Kind{KindMetric, "nope"}}, "未知"},
		{Manifest{ProtocolVersion: 2, Provides: []Kind{KindMetric, KindMetric}}, "重复"},
		{Manifest{Kind: KindDataset}, "dataset_source 类型需要 protocolVersion 2"},
		{Manifest{Kind: KindMarket, ProtocolVersion: 2}, "markets"},
		{Manifest{ProtocolVersion: 2, Markets: []string{"us"}}, "大写"},
		{Manifest{Markets: []string{"US"}}, "markets 需要 protocolVersion 2"},
		{Manifest{ProtocolVersion: 2, MaxBatch: 5000}, "maxBatch"},
		{Manifest{ProtocolVersion: 2, MaxConcurrency: 100}, "maxConcurrency"},
	}
	for _, c := range cases {
		m := c.m
		m.Name, m.Version = "v2_case", "1"
		if m.Kind == "" {
			m.Kind = KindMetric
		}
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: want %q, got %v", c.m, c.want, err)
		}
	}
}

func TestValidateIDAcceptsV2Kinds(t *testing.T) {
	for _, k := range []Kind{KindMarket, KindDataset, KindStock} {
		if err := ValidateID(k, "us-market"); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
	if err := ValidateID("nope", "Bad Name"); err == nil || !strings.Contains(err.Error(), "name") || !strings.Contains(err.Error(), "类型") {
		t.Fatalf("invalid id accepted: %v", err)
	}
}

func TestParseAndCompareVersions(t *testing.T) {
	for _, s := range []string{"dev", "main-8bffea8", "nightly-20261217-8bffea8", "sha-8bffea8", "1.9", ""} {
		if _, ok := ParseVersion(s); ok {
			t.Errorf("%q parsed as semver", s)
		}
		if !IsDevVersion(s) {
			t.Errorf("%q should be a dev build", s)
		}
	}
	order := []string{"1.8.9", "v1.9.0-alpha", "1.9.0-alpha.1", "1.9.0-alpha.beta", "1.9.0-beta.2", "1.9.0-beta.11", "1.9.0-rc.1", "v1.9.0", "1.10.0", "2.0.0"}
	for i := range order {
		for j := range order {
			a, _ := ParseVersion(order[i])
			b, ok := ParseVersion(order[j])
			if !ok {
				t.Fatalf("parse %q", order[j])
			}
			if got, want := a.Compare(b), sign(i-j); got != want {
				t.Errorf("%s vs %s = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
}

func TestCheckHostVersion(t *testing.T) {
	m := Manifest{Name: "us-market", Kind: KindMarket, Version: "0.1.0", ProtocolVersion: 2, Markets: []string{"US"}, MinHostVersion: "1.9.0"}
	for _, host := range []string{"v1.9.0", "1.9.1", "v2.0.0", "dev", "main-8bffea8", "nightly-20261217-8bffea8"} {
		if err := m.CheckHostVersion(host); err != nil {
			t.Errorf("host %s rejected: %v", host, err)
		}
	}
	for _, host := range []string{"v1.8.9", "1.9.0-rc.1", "v0.1.0"} {
		err := m.CheckHostVersion(host)
		if err == nil || !strings.Contains(err.Error(), "需要主程序 1.9.0 或更高版本") || !strings.Contains(err.Error(), "请先升级主程序") {
			t.Errorf("host %s: want plain-language rejection, got %v", host, err)
		}
	}
	if err := (Manifest{Name: "old", Kind: KindMetric, Version: "1"}).CheckHostVersion("v0.0.1"); err != nil {
		t.Fatalf("manifest without minHostVersion rejected: %v", err)
	}
	if err := (Manifest{Name: "future", Kind: KindMetric, Version: "1", ProtocolVersion: 3}).CheckHostVersion("dev"); err == nil || !strings.Contains(err.Error(), "协议 v3") {
		t.Fatalf("future protocol: %v", err)
	}
	SetHostVersion("v1.8.0")
	defer SetHostVersion("dev")
	if HostVersion() != "v1.8.0" || m.CheckHost() == nil {
		t.Fatal("CheckHost should use SetHostVersion")
	}
}
