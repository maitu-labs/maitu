package main

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	newsds "market-thermometer/internal/datasource/news"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
)

// applyRuntimeNews 按当前 scheduleOn/newsMode 绑定新闻源。
// setup 阶段以零值标志先跑一次，serve 启动标志生效后由 startServeNews 再跑一次。
func (a *app) applyRuntimeNews(cfg *config.Config) {
	newsSources := a.buildNewsSources(cfg)
	a.news.SetConfiguredSources(cfg.News.Sources)
	a.mu.Lock()
	scheduleOn, newsMode := a.scheduleOn, a.newsMode
	a.mu.Unlock()
	if !newsCollectionEnabled(cfg, scheduleOn, newsMode) {
		newsSources = nil
	}
	newsKey := newsRuntimeKey(cfg, scheduleOn, newsMode)
	a.mu.Lock()
	newsChanged := a.newsConfigKey != newsKey
	if newsChanged {
		a.newsConfigKey = newsKey
	}
	a.mu.Unlock()
	if newsChanged {
		a.news.Reconfigure(newsSources)
	}
}

// startServeNews 是 cmdServe 在 setup 之后设置启动标志的可测入口。
func (a *app) startServeNews(scheduleOn bool, newsMode string) error {
	if newsMode != "auto" && newsMode != "on" && newsMode != "off" {
		return fmt.Errorf("-news 必须是 auto、on 或 off")
	}
	a.mu.Lock()
	a.scheduleOn = scheduleOn
	a.newsMode = newsMode
	a.mu.Unlock()
	a.applyRuntimeNews(a.currentCfg())
	return nil
}

// enableNewsOnce 供 mt news fetch 等一次性命令显式启用新闻源，
// 不复用 serve 的 schedule/newsMode 判断。
func (a *app) enableNewsOnce() {
	a.news.Reconfigure(a.buildNewsSources(a.currentCfg()))
}

func newsCollectionEnabled(cfg *config.Config, scheduleOn bool, mode string) bool {
	if cfg == nil || !cfg.News.Enabled || mode == "off" {
		return false
	}
	return mode == "on" || scheduleOn
}

func newsRuntimeKey(cfg *config.Config, scheduleOn bool, mode string) string {
	if cfg == nil {
		return "disabled"
	}
	return strings.Join([]string{
		fmt.Sprintf("%t", cfg.News.Enabled),
		strings.Join(cfg.News.Sources, ","),
		fmt.Sprintf("%t", cfg.News.Proxy),
		cfg.HTTPProxy,
		fmt.Sprintf("%t", scheduleOn), mode,
		strings.Join(activePluginsOfKind(plugin.KindNews, nil), ","), // 安装、卸载、启停外部新闻插件后热重载要重新绑定
	}, "|")
}

func (a *app) buildNewsSources(cfg *config.Config) []ds.NewsSource {
	if cfg == nil || !cfg.News.Enabled {
		return nil
	}
	transport, err := outboundTransport(cfg, cfg.News.Proxy)
	if err != nil {
		log.Printf("新闻代理配置无效，改用直连：%v", err)
		transport = directTransport()
	}
	all := newsds.NewBuiltin(&http.Client{Timeout: 15 * time.Second, Transport: transport})
	byName := make(map[string]ds.NewsSource, len(all))
	for _, source := range all {
		byName[source.Name()] = source
	}
	if a.tdxMonitor != nil {
		byName["tdx_unusual"] = job.NewTDXUnusualNewsSource(a.store, a.tdxMonitor)
	}
	selected := make([]ds.NewsSource, 0, len(cfg.News.Sources))
	picked := map[string]bool{}
	addPlugin := func(name string) bool {
		if picked[name] || !isPluginActive(plugin.KindNews, name) {
			return false
		}
		source, err := ds.BuildNews(name, ds.Env{Now: time.Now})
		if err != nil {
			return false
		}
		picked[name] = true
		selected = append(selected, source)
		return true
	}
	for _, name := range cfg.News.Sources {
		if source, ok := byName[name]; ok {
			if !picked[name] {
				picked[name] = true
				selected = append(selected, source)
			}
		} else if !addPlugin(name) { // 外部新闻插件（news_source），内置同名源优先
			log.Printf("未知或已停用的新闻源 %q，已跳过", name)
		}
	}
	// 已安装并启用的外部新闻插件自动加入（设置页只列内置源；在插件页停用即可不再轮询）。
	for _, name := range activePluginsOfKind(plugin.KindNews, nil) {
		addPlugin(name)
	}
	return selected
}
