package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"market-thermometer/internal/plugin"
)

// 仅在用户打开系统菜单时触发。插件更新和读取本地构建信息都不触发。
func (s *Server) checkRelease(w http.ResponseWriter, r *http.Request) {
	var update string
	if current, ok := plugin.ParseVersion(s.opt.Version); ok {
		cfg, err := s.currentConfig(r.Context())
		if err == nil && !cfg.DisableUpdateCheck {
			ctx := context.WithoutCancel(r.Context())
			update = s.releaseUpdate(ctx, current, func() string {
				return latestRelease(ctx, cfg.HTTPProxy)
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"update": update})
}

type releaseAttempt struct {
	CheckedAt time.Time `json:"checkedAt"`
	Tag       string    `json:"tag"`
}

const releaseAttemptKey = "github_release_check"

// 先记下尝试时间，即使查询失败或中途重启，24 小时内也不会再次出站。
// 缓存的是正式版标签，升级或换用其他版本后仍按当前版本重新比较。
func (s *Server) releaseUpdate(ctx context.Context, current plugin.Version, fetch func() string) string {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	raw, err := s.store.Meta(ctx, releaseAttemptKey)
	if err != nil {
		return ""
	}
	var attempt releaseAttempt
	now := s.now()
	refresh := json.Unmarshal([]byte(raw), &attempt) != nil || attempt.CheckedAt.After(now) || now.Sub(attempt.CheckedAt) >= 24*time.Hour
	if refresh {
		attempt = releaseAttempt{CheckedAt: now}
		if err := s.saveReleaseAttempt(ctx, attempt); err != nil {
			return ""
		}
		attempt.Tag = fetch()
	}
	v, ok := plugin.ParseVersion(attempt.Tag)
	if !ok || v.Pre != "" || attempt.Tag != "v"+v.String() {
		return ""
	}
	if refresh && s.saveReleaseAttempt(ctx, attempt) != nil {
		return ""
	}
	if v.Compare(current) > 0 {
		return attempt.Tag
	}
	return ""
}

func (s *Server) saveReleaseAttempt(ctx context.Context, attempt releaseAttempt) error {
	b, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return s.store.SetMeta(ctx, releaseAttemptKey, string(b))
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
