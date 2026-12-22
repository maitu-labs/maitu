package main

import (
	"flag"
	"io"
	"testing"

	"market-thermometer/internal/web"
)

func TestResolveClientIPHeader(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		env     string
		want    string
		wantErr bool
	}{
		{"default is auto", nil, "", "", false},
		{"blank env keeps default", nil, "  ", "", false},
		{"env", nil, "x-real-ip", "X-Real-IP", false},
		{"flag beats env", []string{"-client-ip-header", "Cf-Connecting-IP"}, "X-Real-IP", "Cf-Connecting-IP", false},
		{"explicit auto beats env", []string{"-client-ip-header", "auto"}, "X-Real-IP", "", false},
		{"spoofable header rejected", nil, "X-Forwarded-For", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			header := fs.String("client-ip-header", "auto", "")
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := resolveClientIPHeader(fs, *header, func(string) string { return tc.env })
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %q, %v; want %q, err=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestResolveProxyTrust(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		env       map[string]string
		wantTrust bool
		wantNets  int
		wantErr   bool
	}{
		{"defaults", nil, nil, false, 2, false},
		{"empty env keeps defaults", nil, map[string]string{"MT_TRUST_PROXY": "", "MT_TRUSTED_PROXIES": "  "}, false, 2, false},
		{"env enables", nil, map[string]string{"MT_TRUST_PROXY": "true", "MT_TRUSTED_PROXIES": "10.89.0.0/24"}, true, 1, false},
		{"env numeric bool", nil, map[string]string{"MT_TRUST_PROXY": "1"}, true, 2, false},
		{"flag beats env", []string{"-trust-proxy=false", "-trusted-proxies", "10.0.0.1,10.0.0.2,10.0.0.3"}, map[string]string{"MT_TRUST_PROXY": "true", "MT_TRUSTED_PROXIES": "10.89.0.0/24"}, false, 3, false},
		{"invalid bool", nil, map[string]string{"MT_TRUST_PROXY": "yes-please"}, false, 0, true},
		{"invalid cidr", nil, map[string]string{"MT_TRUSTED_PROXIES": "not-a-cidr"}, false, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			trust := fs.Bool("trust-proxy", false, "")
			nets := fs.String("trusted-proxies", web.DefaultTrustedProxies, "")
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			getenv := func(k string) string { return tc.env[k] }
			gotTrust, gotNets, err := resolveProxyTrust(fs, *trust, *nets, getenv)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gotTrust != tc.wantTrust || len(gotNets) != tc.wantNets {
				t.Fatalf("got trust=%v nets=%v, want trust=%v %d nets", gotTrust, gotNets, tc.wantTrust, tc.wantNets)
			}
		})
	}
}
