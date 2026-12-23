package config

import "testing"

func TestAccessURL(t *testing.T) {
	for _, tc := range []struct {
		listen string
		hosts  []string
		want   string
	}{
		{"0.0.0.0:8080", []string{"mt.example.com"}, "https://mt.example.com"},
		{"0.0.0.0:8080", []string{"10.0.0.2", "nas", "nas.local", "MT.Example.com."}, "https://mt.example.com"},
		{"127.0.0.1:8080", nil, ""},
		{"0.0.0.0:8080", []string{"nas.lan"}, ""},
		{"192.168.1.5:8080", nil, "http://192.168.1.5:8080"},
		{"[::1]:8080", nil, ""},
		{"localhost:8080", nil, ""},
	} {
		c := &Config{Listen: tc.listen, AllowedHosts: tc.hosts}
		if got := c.AccessURL(); got != tc.want {
			t.Errorf("%s %v: %q want %q", tc.listen, tc.hosts, got, tc.want)
		}
	}
}
