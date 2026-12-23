package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	pmarket "market-thermometer/internal/plugin/market"
	"market-thermometer/internal/store"
)

// 插件与功能模块中心：支持插件市场浏览、官方/第三方插件源管理、安装、升级、配置、测试、卸载，以及可选侧栏模块开关。

func (s *Server) plugins(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	modules, err := s.store.UIModules(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if s.opt.PluginManager != nil {
		items, srcs, err := s.opt.PluginManager.Catalog(ctx)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		if items == nil {
			items = []pmarket.MarketItem{}
		}
		if srcs == nil {
			srcs = []store.PluginSourceRecord{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":   items,
			"sources": srcs,
			"modules": modules,
		})
		return
	}

	// 单测或极简模式下无 PluginManager 时的回退列表
	items := []pmarket.MarketItem{}
	for _, m := range plugin.All() {
		if m.Builtin {
			continue
		}
		it := pmarket.MarketItem{
			ID:           m.ID(),
			Name:         m.Name,
			Kind:         m.Kind,
			KindLabel:    plugin.KindLabel[m.Kind],
			Label:        m.Label,
			Description:  m.Description,
			Runtime:      m.Runtime,
			Installed:    true,
			Version:      m.Version,
			Enabled:      true,
			State:        "已就绪",
			Editable:     true,
			Metrics:      m.Metrics,
			Capabilities: m.Capabilities,
			Config:       m.Config,
			Values:       map[string]string{},
		}
		if p := ext.Get(m.ID()); p != nil {
			st := p.Status()
			it.Process = &st
			it.Enabled = !st.Disabled
			it.Values = plugin.Mask(m.Config, p.Config())
			it.State = pmarket.ProcessState(st, false)
		}
		it.Testable = it.Enabled && (m.Kind == plugin.KindMetric || m.Kind == plugin.KindStock || m.Kind == plugin.KindFund || m.Kind == plugin.KindCrypto || m.Kind == plugin.KindPrediction)
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":   items,
		"sources": []store.PluginSourceRecord{},
		"modules": modules,
	})
}

func (s *Server) installPlugin(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	var req struct {
		SourceID      string `json:"sourceId"`
		ID            string `json:"id"`
		Version       string `json:"version"`
		AllowUnsigned bool   `json:"allowUnsigned"`
		Password      string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeErr(w, http.StatusBadRequest, "请指定要安装的插件 ID")
		return
	}
	if !s.verifyAdminPassword(w, r, req.Password, reauthPrompt) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := s.opt.PluginManager.Install(ctx, pmarket.InstallRequest{
		SourceID: req.SourceID, PluginID: req.ID, Version: req.Version, AllowUnsigned: req.AllowUnsigned,
	})
	err = s.opt.PluginManager.ScrubErr(ctx, req.ID, err) // 错误会回给前端、写进审计：抹掉配置里的密钥值
	if errors.Is(err, pmarket.ErrUnsignedNeedsConfirm) {
		// 未签名的源：服务端强制要求二次确认，不只靠前端弹窗。
		writeJSON(w, http.StatusConflict, map[string]any{"code": http.StatusConflict, "error": err.Error(), "needConfirmUnsigned": true})
		return
	}
	action := "plugin.install"
	if res.Previous != "" {
		action = "plugin.upgrade"
	}
	detail := map[string]any{"sourceId": req.SourceID, "requestedVersion": req.Version, "signature": res.Signature, "previous": res.Previous}
	if err != nil {
		detail["error"] = err.Error()
		s.audit(r.Context(), action+".failed", req.ID, detail)
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	detail["sourceId"], detail["version"] = res.Record.SourceID, res.Record.Version
	if res.Signature == pmarket.SigUnsigned || res.Signature == pmarket.SigLocal {
		detail["unsignedConfirmed"] = true
	}
	s.audit(r.Context(), action, res.Record.ID, detail)
	writeJSON(w, http.StatusOK, pluginInstallResponse(res))
}

// pluginInstallResponse 是安装 / 升级 / 回滚接口的响应。安装记录里有插件配置（含 API Key 等密钥），
// 只给打码后的（T3 实测：原来原样带回了明文 Key）。
func pluginInstallResponse(res pmarket.InstallResult) map[string]any {
	return map[string]any{"ok": true, "installed": pmarket.MaskRecord(res.Record), "previous": res.Previous}
}

// rollbackPlugin 回滚到上一个版本（同样先做健康检查再切换），需要再次输入管理员口令。
func (s *Server) rollbackPlugin(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	id := r.PathValue("kind") + "/" + r.PathValue("name")
	var req struct {
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if !s.verifyAdminPassword(w, r, req.Password, reauthPrompt) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := s.opt.PluginManager.Rollback(ctx, id)
	err = s.opt.PluginManager.ScrubErr(ctx, id, err)
	if err != nil {
		s.audit(r.Context(), "plugin.rollback.failed", id, map[string]any{"from": res.Previous, "signature": res.Signature, "error": err.Error()})
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "plugin.rollback", id, map[string]any{"from": res.Previous, "to": res.Record.Version, "signature": res.Signature})
	writeJSON(w, http.StatusOK, pluginInstallResponse(res))
}

func (s *Server) uninstallPlugin(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	id := r.PathValue("kind") + "/" + r.PathValue("name")
	if err := s.opt.PluginManager.Uninstall(r.Context(), id); err != nil {
		writeInternal(w, http.StatusBadRequest, s.opt.PluginManager.ScrubErr(r.Context(), id, err))
		return
	}
	s.audit(r.Context(), "plugin.uninstall", id, nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) savePlugin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("kind") + "/" + r.PathValue("name")
	var req struct {
		Enabled bool              `json:"enabled"`
		Config  map[string]string `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if s.opt.PluginManager != nil {
		if err := s.opt.PluginManager.UpdateConfig(r.Context(), id, req.Enabled, req.Config); err != nil {
			writeInternal(w, http.StatusBadRequest, s.opt.PluginManager.ScrubErr(r.Context(), id, err))
			return
		}
		s.audit(r.Context(), "plugin.config", id, map[string]any{"enabled": req.Enabled})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	m, ok := plugin.Get(plugin.Kind(r.PathValue("kind")), r.PathValue("name"))
	if !ok {
		writeErr(w, http.StatusNotFound, "插件不存在")
		return
	}
	p := ext.Get(m.ID())
	if p == nil {
		writeErr(w, http.StatusBadRequest, "插件尚未安装或挂载")
		return
	}
	cfg := plugin.Merge(m.Config, p.Config(), req.Config)
	if req.Enabled {
		if err := plugin.ValidateConfig(m.Config, cfg); err != nil {
			writeInternal(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := s.store.SavePluginConfig(r.Context(), m.ID(), store.PluginConfig{Enabled: req.Enabled, Config: cfg}); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	p.SetConfig(cfg)
	p.SetEnabled(req.Enabled)
	_ = s.reloadRuntime(r.Context(), "plugin.config") // 失败已记录日志
	s.audit(r.Context(), "plugin.config", m.ID(), map[string]any{"enabled": req.Enabled})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) addPluginSource(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	var req struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		Password string `json:"password"`
		PubKey   string `json:"pubkey"` // 可选：第三方源的 minisign 公钥，填了就固定下来
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.URL) == "" {
		writeErr(w, http.StatusBadRequest, "请填写插件源地址（Git 仓库地址或 registry.json 地址）")
		return
	}
	// 插件源决定了可安装的可执行代码来源，与安装插件一样要求再次输入管理员口令。
	if !s.verifyAdminPassword(w, r, req.Password, reauthPrompt) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	src, err := s.opt.PluginManager.AddSource(ctx, req.Name, req.URL, req.PubKey)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "plugin.source.add", src.ID, map[string]any{"name": src.Name, "url": src.URL, "keyId": src.KeyID, "signed": src.Signed})
	writeJSON(w, http.StatusOK, src)
}

func (s *Server) refreshPluginSources(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	var err error
	if req.ID != "" {
		_, err = s.opt.PluginManager.RefreshSource(ctx, req.ID)
	} else {
		err = s.opt.PluginManager.RefreshAllSources(ctx)
	}
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) removePluginSource(w http.ResponseWriter, r *http.Request) {
	if s.opt.PluginManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "插件市场管理器未启用")
		return
	}
	id := r.PathValue("id")
	if err := s.opt.PluginManager.RemoveSource(r.Context(), id); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "plugin.source.remove", id, nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) uiModulesGet(w http.ResponseWriter, r *http.Request) {
	mods, err := s.store.UIModules(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, mods)
}

func (s *Server) uiModulesSave(w http.ResponseWriter, r *http.Request) {
	var req map[string]bool
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.store.SaveUIModules(r.Context(), req); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if s.opt.OnModules != nil {
		s.opt.OnModules()
	}
	s.invalidateDataHealth()
	mods, _ := s.store.UIModules(r.Context())
	s.audit(r.Context(), "ui.modules", "sidebar", map[string]any{"modules": req})
	writeJSON(w, http.StatusOK, mods)
}

// testPlugin 对各类已安装插件做一次真实连通性验证调用。
func (s *Server) testPlugin(w http.ResponseWriter, r *http.Request) {
	m, ok := plugin.Get(plugin.Kind(r.PathValue("kind")), r.PathValue("name"))
	if !ok {
		writeErr(w, http.StatusNotFound, "插件不存在")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	to := s.now()
	from := to.AddDate(0, 0, -30)
	began := time.Now()
	res := map[string]any{}
	var err error
	env := ds.Env{HTTP: &http.Client{Timeout: 45 * time.Second}, Now: s.now}

	switch m.Kind {
	case plugin.KindMetric:
		hub := s.getHub()
		metrics := hub.Provides(m.Name)
		if len(metrics) > 0 {
			var pts []ds.Point
			pts, err = hub.FetchFrom(ctx, m.Name, metrics[0], from, to)
			res["target"], res["count"] = string(metrics[0]), len(pts)
			if n := len(pts); n > 0 {
				res["last"] = pts[n-1]
			}
		} else {
			src, berr := ds.BuildSource(m.Name, env)
			if berr != nil {
				err = berr
				break
			}
			prov := src.Provides()
			if len(prov) == 0 {
				err = fmt.Errorf("插件未声明任何指标")
				break
			}
			pts, ferr := src.Fetch(ctx, prov[0], from, to)
			err = ferr
			res["target"], res["count"] = string(prov[0]), len(pts)
			if n := len(pts); n > 0 {
				res["last"] = pts[n-1]
			}
		}
	case plugin.KindStock:
		var bars []ds.StockBar
		bars, err = s.runner.TestStockSource(ctx, m.Name, "600000", from.Format("2006-01-02"))
		res["target"], res["count"] = "600000", len(bars)
		if n := len(bars); n > 0 {
			res["last"] = bars[n-1]
		}
	case plugin.KindFund:
		src, berr := ds.BuildFund(m.Name, env)
		if berr != nil {
			err = berr
			break
		}
		navs, nerr := src.NAV(ctx, "110011", from.Format("2006-01-02"))
		err = nerr
		res["target"], res["count"] = "110011", len(navs)
		if n := len(navs); n > 0 {
			res["last"] = navs[n-1]
		}
	case plugin.KindCrypto:
		src, berr := ds.BuildKline(m.Name, env)
		if berr != nil {
			err = berr
			break
		}
		price, perr := src.Price(ctx, "BTCUSDT")
		err = perr
		res["target"], res["count"] = "BTCUSDT", 1
		if err == nil {
			res["last"] = map[string]any{"symbol": "BTCUSDT", "price": price}
		}
	case plugin.KindPrediction:
		src, berr := ds.BuildPrediction(m.Name, env)
		if berr != nil {
			err = berr
			break
		}
		evs, eerr := src.Search(ctx, "bitcoin", 3)
		err = eerr
		res["target"], res["count"] = "bitcoin", len(evs)
		if len(evs) > 0 {
			res["last"] = map[string]any{"slug": evs[0].Slug, "title": evs[0].Title}
		}
	default:
		err = fmt.Errorf("%s 请在对应业务页面测试", plugin.KindLabel[m.Kind])
	}
	res["elapsedMs"] = time.Since(began).Milliseconds()
	if err != nil {
		if s.opt.PluginManager != nil {
			err = s.opt.PluginManager.ScrubErr(ctx, m.ID(), err)
		}
		res["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}
