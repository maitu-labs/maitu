package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/config"
)

// passwordHash 优先返回数据库里的登录口令哈希，回退到启动 Options（兼容单测与旧方式）。
func (s *Server) passwordHash(ctx context.Context) (string, error) {
	if h, err := s.store.LoadAdminPasswordHash(ctx); err != nil {
		return "", err
	} else if h != "" {
		return h, nil
	}
	return s.opt.PasswordHash, nil
}

// authStatus 无鉴权接口：告知前端是否已初始化登录口令、初始化是否需要 setup token，以及当前浏览器是否已登录。
func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	h, err := s.passwordHash(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	authed := false
	if c, err := r.Cookie(sessionCookie); err == nil {
		if ok, err := s.store.ValidSession(r.Context(), c.Value, s.now()); err == nil && ok {
			authed = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{
		"initialized":        h != "",
		"authenticated":      authed,
		"setupTokenRequired": h == "" && !s.setupLoopbackBypass(r),
	})
}

const setupTokenRequiredMsg = "初始化令牌缺失或不正确：请查看数据目录下的 setup-token 文件（启动日志会提示其路径）"

// authSetup 首次零配置启动初始化登录口令（仅当库内尚无口令时允许调用一次）。
// 必须携带启动时生成的一次性 setup token；本机回环直连（且未经反代）可按配置免令牌。
func (s *Server) authSetup(w http.ResponseWriter, r *http.Request) {
	cur, err := s.passwordHash(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if cur != "" {
		writeErr(w, http.StatusConflict, "登录口令已初始化，请直接登录")
		return
	}
	var req struct {
		Password   string `json:"password"`
		SetupToken string `json:"setupToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.setupTokenOK(r, req.SetupToken) {
		writeErr(w, http.StatusForbidden, setupTokenRequiredMsg)
		return
	}
	pw, ok := newPasswordOK(w, req.Password)
	if !ok {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	now := s.now()
	token := newToken()
	if err := s.store.SetAdminPasswordSession(r.Context(), string(hash), token, now, sessionTTL, true); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusConflict, "登录口令已初始化，请直接登录")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if s.opt.SetupTokenFile != "" {
		if err := os.Remove(s.opt.SetupTokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("删除 setup-token 文件失败（口令已设置，令牌已失效）：%v", err)
		}
	}
	s.audit(r.Context(), "auth.setup", "admin", map[string]any{"zeroConfig": true})
	s.setSessionCookie(w, r, token)
	s.rememberDevice(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// authChangePassword 修改登录口令（须校验当前口令）。
func (s *Server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	np, ok := newPasswordOK(w, req.NewPassword)
	if !ok {
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	// 会话被盗用时，旧口令校验同样可被暴力尝试，同样有失败限流。
	if !s.verifyAdminPassword(w, r, req.OldPassword, reauthText{empty: "请输入当前口令", wrong: "当前口令不正确", wrongStatus: http.StatusForbidden, signedIn: true}) {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(np), bcrypt.DefaultCost)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	token := newToken()
	if err := s.store.SetAdminPasswordSession(r.Context(), string(hash), token, s.now(), sessionTTL, false); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "auth.password", "admin", map[string]any{"changed": true})
	s.setSessionCookie(w, r, token)
	s.rememberDevice(w, r) // 旧标识已随改口令全部作废，给当前设备重新发一个
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// configHotReloadKeys / configRestartKeys 声明配置分区的生效方式，必须与 cmd/mt 的 applyRuntime 实际行为一致：
//   - polymarket 的 source/series/historyDays/everyMin/proxy 经 applyRuntimePM 热重建，strategy.minEdge/df 经 UpdateParams 热更新；
//   - 盘口、套利监控与影子策略仅在启动时构建，需检查它们依赖的系列、来源与代理。
var (
	configHotReloadKeys = []string{"httpProxy", "disableUpdateCheck", "backfillStart", "sources", "stocks", "funds", "crypto", "polymarket", "news", "ai"}
	configRestartKeys   = []string{"listen", "allowedHosts", "polymarket.book", "polymarket.arb", "polymarket.strategy.shadow"}
)

// restartKeysChanged 返回本次保存中变更了的「需重启生效」配置项。
func restartKeysChanged(prev, next *config.Config) []string {
	var changed []string

	if prev == nil {
		prev = config.Default()
	}
	prevListen, prevHosts := prev.Listen, prev.AllowedHosts
	if prevListen != next.Listen {
		changed = append(changed, "listen")
	}
	if !slices.Equal(prevHosts, next.AllowedHosts) {
		changed = append(changed, "allowedHosts")
	}
	a, b := prev.Polymarket, next.Polymarket
	proxy := func(c *config.Config, enabled bool) string {
		if enabled {
			return c.HTTPProxy
		}
		return ""
	}
	sourceChanged := a.Source != b.Source || proxy(prev, a.Proxy) != proxy(next, b.Proxy)
	seriesChanged := !slices.Equal(a.Series, b.Series)
	spotChanged := b.Book.WS && proxy(prev, prev.Crypto.Proxy) != proxy(next, next.Crypto.Proxy)
	if !reflect.DeepEqual(normalizedBook(a.Book), normalizedBook(b.Book)) || b.Book.EveryMs > 0 && (sourceChanged || seriesChanged && len(b.Book.Series) == 0 || spotChanged) {
		changed = append(changed, "polymarket.book")
	}
	if sourceChanged || seriesChanged {
		changed = append(changed, "polymarket.arb")
	}
	if a.Strategy.Shadow != b.Strategy.Shadow {
		changed = append(changed, "polymarket.strategy.shadow")
	}
	return changed
}

func normalizedBook(book config.PMBook) config.PMBook {
	if len(book.Series) == 0 {
		book.Series = nil
	}
	return book
}

// reloadRuntime 触发运行时热重载；失败时记录日志并返回给调用方用于提示（不再静默吞掉）。
func (s *Server) reloadRuntime(ctx context.Context, reason string) error {
	if s.opt.OnReload == nil {
		return nil
	}
	if err := s.opt.OnReload(ctx); err != nil {
		log.Printf("运行时热重载失败（%s）: %v", reason, err)
		return err
	}
	return nil
}

const reloadFailedWarning = "配置已保存，但运行时热重载失败，部分配置需重启后生效（详见服务日志）"

// configGet 返回数据库化的全部系统配置、存储引擎状态与热重载信息。
func (s *Server) configGet(w http.ResponseWriter, r *http.Request) {
	cfg, source, updatedAt, ok, err := s.store.LoadAppConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		if s.opt.Config != nil {
			cfg = s.opt.Config.Clone()
			source = s.opt.ConfigSource
		} else {
			cfg = config.Default()
			source = "default"
		}
	}
	mainPath, tickPath := s.store.Paths()
	writeJSON(w, http.StatusOK, map[string]any{
		"config":          cfg.Masked(), // 代理凭据、options 与插件 config 中的密钥字段打掩码，保存时由 RestoreMasked 还原
		"defaults":        config.Default(),
		"source":          source,
		"updatedAt":       updatedAt,
		"dbPath":          mainPath,
		"tickDbPath":      tickPath,
		"engineStats":     s.store.EngineStats(),
		"hotReloadKeys":   configHotReloadKeys,
		"restartKeys":     configRestartKeys,
		"pluginsReadOnly": true,          // configSave 始终保留旧 Plugins，Web 端不可写
		"aiStatus":        s.ai.Status(), // config.ai 不含密钥，这里只给是否已设置与掩码
	})
}

// configSave 将 Web 编辑的配置写入数据库并触发运行时热重载（仅监听端口变更才需重启）。
func (s *Server) configSave(w http.ResponseWriter, r *http.Request) {
	var request struct {
		config.Config
		ConfirmPublic bool `json:"confirmPublic"`
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var raw map[string]json.RawMessage
	aiSubmitted := false
	if err := json.Unmarshal(body, &raw); err == nil {
		if _, configured := raw["news"]; configured {
			request.Config.MarkNewsConfigured()
		}
		_, aiSubmitted = raw["ai"]
	}
	var secret struct {
		AI aiSecretFields `json:"ai"`
	}
	_ = json.Unmarshal(body, &secret)
	next := request.Config
	if err := next.Normalize(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.configSaveMu.Lock()
	defer s.configSaveMu.Unlock()
	prev, _, _, ok, err := s.store.LoadAppConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !ok && s.opt.Config != nil {
		prev = s.opt.Config.Clone()
	}
	// 前端原样回传的掩码值（代理凭据、options 密钥字段）还原为库内真实值。
	next.RestoreMasked(prev)
	if err := next.ValidateNetwork(prev); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// AI 密钥：未提交 ai 分区时整块保留；提交了但密钥为空或掩码时保留原密钥，显式 clearApiKey 才清空。
	var prevAI config.AI
	if prev != nil {
		prevAI = prev.AI
	}
	if aiSubmitted && prevAI.APIKeyReadFailed && !secret.AI.changesKey() {
		writeErr(w, http.StatusInternalServerError, "读取原 AI 密钥失败，配置未保存")
		return
	}
	if !aiSubmitted {
		next.AI = prevAI
	} else if next.AI.APIKey, err = ai.MergeKey(prevAI, next.AI.BaseURL, secret.AI.APIKey, secret.AI.ClearAPIKey); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	prevListen := config.Default().Listen
	if prev != nil {
		prevListen = prev.Listen
	}
	if prevListen != next.Listen && publicListen(next.Listen) && !request.ConfirmPublic {
		writeErr(w, http.StatusBadRequest, "更改为非回环监听地址需要确认")
		return
	}
	pinProtectedConfig(&next, prev)
	hotApplied, warnings, err := s.commitConfig(r.Context(), &next, "config.save", aiSubmitted && secret.AI.changesKey())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}

	restartChanged := restartKeysChanged(prev, &next)
	restartRequired := len(restartChanged) > 0

	s.audit(r.Context(), "config.save", "app_config", map[string]any{
		"listen":          next.Listen,
		"httpProxy":       next.HTTPProxy,
		"hotApplied":      hotApplied,
		"restartRequired": restartRequired,
		"restartKeys":     restartChanged,
		"reloadFailed":    len(warnings) > 0,
		"aiApiKeyChanged": prevAI.APIKey != next.AI.APIKey,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"config":          next.Masked(),
		"hotApplied":      hotApplied,
		"restartRequired": restartRequired,
		"restartKeys":     restartChanged,
		"warnings":        warnings,
	})
}

// pinProtectedConfig 是 PUT 与 PATCH /api/config 共用的安全边界：config.Plugins 中的手工命令与库路径
// 不能经由 Web 篡改，一律沿用库内旧值（没有旧配置时清空插件）。
func pinProtectedConfig(next, prev *config.Config) {
	if prev != nil {
		next.Plugins = prev.Plugins
		next.DBPath = prev.DBPath
		next.TickDBPath = prev.TickDBPath
	} else {
		next.Plugins = nil
	}
}

// commitConfig 是 PUT 与 PATCH /api/config 共用的落库与热生效：写库（含 AI 密钥）、应用 AI 配置、
// 热更新 Polymarket 影子策略参数并触发运行时热重载。返回已热生效的部分与热重载失败时的提示。
// 调用方须持有 configSaveMu，且 next 已通过 Normalize 与 pinProtectedConfig。
// 只有显式替换或清除密钥才精确写入；PATCH 不重建 AI 客户端。
func (s *Server) commitConfig(ctx context.Context, next *config.Config, reason string, changeKey bool) (hotApplied, warnings []string, err error) {
	save := s.store.SaveAppConfigKeepAIKey
	if changeKey {
		save = s.store.SaveAppConfigWithAIKey
	}
	if err := save(ctx, next, "db", s.now()); err != nil {
		return nil, nil, err
	}
	if reason == "config.save" && !next.AI.APIKeyReadFailed {
		s.ai.Apply(next.AI, next.HTTPProxy)
	}
	if s.opt.PMShadow != nil {
		s.opt.PMShadow.UpdateParams(next.Polymarket.Strategy.MinEdge, next.Polymarket.Strategy.DF)
		hotApplied = append(hotApplied, "polymarket.strategy.minEdge", "polymarket.strategy.df")
	}
	if s.opt.OnReload != nil {
		if rerr := s.reloadRuntime(ctx, reason); rerr == nil {
			hotApplied = append(hotApplied, "runtime")
		} else {
			warnings = append(warnings, reloadFailedWarning)
		}
	}
	return hotApplied, warnings, nil
}

// configReset 将数据库配置重置为内置零配置默认值并热更新。
func (s *Server) configReset(w http.ResponseWriter, r *http.Request) {
	def := config.Default()

	s.configSaveMu.Lock()
	defer s.configSaveMu.Unlock()
	prev, _, _, ok, err := s.store.LoadAppConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		prev = s.opt.Config
	}
	if prev != nil {
		def.Plugins = prev.Plugins
		def.DBPath = prev.DBPath
		def.TickDBPath = prev.TickDBPath
		def.AI = prev.AI // AI 配置与密钥在独立 Tab 管理，重置系统配置不清除
	}
	restartChanged := restartKeysChanged(prev, def)
	if err := s.store.SaveAppConfigKeepAIKey(r.Context(), def, "default", s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !def.AI.APIKeyReadFailed {
		s.ai.Apply(def.AI, def.HTTPProxy)
	}
	if s.opt.PMShadow != nil {
		s.opt.PMShadow.UpdateParams(def.Polymarket.Strategy.MinEdge, def.Polymarket.Strategy.DF)
	}
	var warnings []string
	if err := s.reloadRuntime(r.Context(), "config.reset"); err != nil {
		warnings = append(warnings, reloadFailedWarning)
	}
	s.audit(r.Context(), "config.reset", "app_config", map[string]any{"resetTo": "default", "reloadFailed": len(warnings) > 0})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": def.Masked(), "restartRequired": len(restartChanged) > 0, "restartKeys": restartChanged, "warnings": warnings})
}

// configTestProxy 一键检测出站代理连通性。
func (s *Server) configTestProxy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HTTPProxy string `json:"httpProxy"`
		TargetURL string `json:"targetUrl"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	proxyStr := strings.TrimSpace(req.HTTPProxy)
	if proxyStr == "" || strings.Contains(proxyStr, config.SecretMask) {
		stored := ""
		if cfg, _, _, ok, _ := s.store.LoadAppConfig(r.Context()); ok {
			stored = strings.TrimSpace(cfg.HTTPProxy)
		}
		if proxyStr == "" {
			proxyStr = stored
		} else {
			proxyStr = config.RestoreMaskedURL(proxyStr, stored)
		}
	}
	if proxyStr == "" {
		writeErr(w, http.StatusBadRequest, "请先填写代理地址（如 http://127.0.0.1:7890）")
		return
	}
	u, err := config.ParseProxy(proxyStr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "代理地址格式不正确")
		return
	}
	target := strings.TrimSpace(req.TargetURL)
	if target == "" {
		target = "https://api.telegram.org"
	}
	if tu, err := url.Parse(target); err != nil || (tu.Scheme != "http" && tu.Scheme != "https") || tu.Host == "" {
		writeErr(w, http.StatusBadRequest, "检测目标地址只支持 http/https")
		return
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
	began := time.Now()
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodHead, target, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "检测目标地址格式不正确")
		return
	}
	resp, err := client.Do(httpReq)
	elapsed := time.Since(began).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "elapsedMs": elapsed, "error": "通过代理连接目标失败", "target": target})
		return
	}
	resp.Body.Close()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "elapsedMs": elapsed, "status": resp.StatusCode, "target": target})
}
