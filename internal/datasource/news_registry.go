package datasource

import (
	"fmt"
	"sync"
)

// 外部新闻源（插件 news_source）的注册表。内置新闻源由 internal/datasource/news 直接构造，不经过这里；
// 配置 news.sources 里的名字找不到内置源时，再按名字到这里找外部插件。

type NewsFactory func(env Env) (NewsSource, error)

var (
	newsMu  sync.RWMutex
	newsReg = map[string]NewsFactory{}
)

func UpsertNews(name string, f NewsFactory) {
	newsMu.Lock()
	defer newsMu.Unlock()
	newsReg[name] = f
}

func UnregisterNews(name string) {
	newsMu.Lock()
	defer newsMu.Unlock()
	delete(newsReg, name)
}

// BuildNews 按名称构造外部新闻源。
func BuildNews(name string, env Env) (NewsSource, error) {
	newsMu.RLock()
	f, ok := newsReg[name]
	newsMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("datasource: unknown news plugin %q", name)
	}
	return f(env)
}
