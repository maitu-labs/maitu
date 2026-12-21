package web

import (
	"net/http"

	"market-thermometer/internal/store"
)

// versionView 是 GET /api/version 的响应（v6.1 P2-9）：版本号、提交号、构建时间来自构建时的 -ldflags，
// engine 是分析库引擎（duckdb | sqlite）。只读、要登录；不含地址、路径或任何配置。
type versionView struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"buildDate"`
	Engine    string `json:"engine"`
}

func (s *Server) versionInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.versionDefaults())
}

// versionDefaults 是当前的构建信息；没注入的项用和 `mt version` 一样的占位值（dev / none / unknown）。
func (s *Server) versionDefaults() versionView {
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	return versionView{Version: or(s.opt.Version, "dev"), Commit: or(s.opt.Commit, "none"), BuildDate: or(s.opt.BuildDate, "unknown"), Engine: store.AnalyticalEngine}
}
