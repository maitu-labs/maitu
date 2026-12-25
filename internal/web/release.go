package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"market-thermometer/internal/plugin"
)

// 只供用户操作触发。读取本地构建信息、健康检查和定时任务都不会访问 GitHub。
func (s *Server) checkRelease(w http.ResponseWriter, r *http.Request) {
	var update string
	if current, ok := plugin.ParseVersion(s.opt.Version); ok {
		cfg, err := s.currentConfig(r.Context())
		if err == nil && !cfg.DisableUpdateCheck {
			update = s.releases.check(s.now(), current, func() string {
				return latestRelease(context.WithoutCancel(r.Context()), cfg.HTTPProxy)
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"update": update})
}

type releaseCache struct {
	mu      sync.Mutex
	expires time.Time
	update  string
}

// 同一实例的所有浏览器共用一天的结果。失败也缓存，断网时不随菜单开关反复请求。
func (c *releaseCache) check(now time.Time, current plugin.Version, fetch func() string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !now.Before(c.expires) {
		c.expires = now.Add(24 * time.Hour)
		c.update = ""
		tag := fetch()
		if v, ok := plugin.ParseVersion(tag); ok && v.Pre == "" && tag == "v"+v.String() && v.Compare(current) > 0 {
			c.update = tag
		}
	}
	return c.update
}

func latestRelease(ctx context.Context, proxy string) string {
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Host == "" {
			return ""
		}
		tr.Proxy = http.ProxyURL(u)
	}
	client := &http.Client{
		Transport:     tr,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return fetchRelease(ctx, client)
}

func fetchRelease(ctx context.Context, client *http.Client) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/maitu-labs/maitu/releases/latest", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "ReleaseChecker")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release) != nil || release.Draft || release.Prerelease {
		return ""
	}
	return release.Tag
}
