package job

import (
	"context"
	"net/url"
	"regexp"
	"strconv"

	"market-thermometer/internal/notify"
)

// linksOn 读“消息里带链接”开关，默认开。链接里有本站的访问地址，会写进第三方平台的消息；读不到设置时按关处理。
func (p *Pusher) linksOn(ctx context.Context) bool {
	v, err := p.store.Setting(ctx, SettingLinks)
	return err == nil && v != "off"
}

// SetAccessURL 绑定本站访问地址（config.Config.AccessURL）；没绑定或返回空串时，推送里不带链接。
func (p *Pusher) SetAccessURL(fn func() string) {
	p.mu.Lock()
	p.accessURL = fn
	p.mu.Unlock()
}

func (p *Pusher) siteLink(text, hash string) notify.Link {
	if p == nil || hash == "" {
		return notify.Link{}
	}
	p.mu.RLock()
	fn := p.accessURL
	p.mu.RUnlock()
	if fn == nil {
		return notify.Link{}
	}
	base := fn()
	if base == "" {
		return notify.Link{}
	}
	return notify.Link{Text: SanitizeNewsMarkdown(text), URL: base + "/" + hash}
}

var (
	linkCNCode     = regexp.MustCompile(`^[0-9]{6}$`)
	linkCryptoCode = regexp.MustCompile(`^[A-Z0-9]{2,30}$`)
	linkUSCode     = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$`)
)

// securityHash 与前端 web/src/alertTargetModel.ts 的 alertTargetHref 同一口径（两边单测用例一致）。
func securityHash(kind, code string) string {
	switch {
	case (kind == "stock" || kind == "fund") && linkCNCode.MatchString(code):
		return "#/watch?" + "kind=" + kind + "&code=" + code
	case kind == "crypto" && linkCryptoCode.MatchString(code):
		return "#/markets/crypto?symbol=" + url.QueryEscape(code)
	case kind == "us" && linkUSCode.MatchString(code):
		return "#/us?code=" + url.QueryEscape(code)
	}
	return ""
}

// SecurityLink 返回打开某只证券页面的链接；没有访问地址或代码不合法时为空。
func (p *Pusher) SecurityLink(kind, code, name string) notify.Link {
	if name == "" {
		name = code
	}
	return p.siteLink("打开"+name, securityHash(kind, code))
}

// StrategyLink 返回打开某条自建策略的链接。
func (p *Pusher) StrategyLink(id int64) notify.Link {
	return p.siteLink("打开策略", "#/strategy/edit?key="+url.QueryEscape("cs:"+strconv.FormatInt(id, 10)))
}
