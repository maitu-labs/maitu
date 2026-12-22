package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"market-thermometer/internal/config"
)

const (
	sessionCookie = "mt_session"
	sessionTTL    = 7 * 24 * time.Hour
)

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func isLoopbackIP(raw string) bool {
	ip := net.ParseIP(strings.Trim(raw, "[]"))
	return ip != nil && ip.IsLoopback()
}

// DefaultTrustedProxies 是 -trusted-proxies 的默认值：只信任本机回环上的反向代理。
const DefaultTrustedProxies = "127.0.0.1/32,::1/128"

// ParseTrustedProxies 解析逗号分隔的 CIDR 或单个 IP 列表。
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("无效的可信代理网段 %q", item)
		}
		out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return out, nil
}

// clientAddr 是用于限速与初始化放行判断的来源地址。
type clientAddr struct {
	ip string
	// loopback 仅当真实 RemoteAddr 为回环、且请求未经任何代理转发头时为 true。
	loopback bool
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// forwarded 判断请求是否带有反向代理转发头（同机反代时 RemoteAddr 也是回环，不能据此放行）。
func forwarded(r *http.Request) bool {
	for _, h := range []string{"Cf-Connecting-IP", "X-Real-IP", "X-Forwarded-For", "Forwarded"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// clientIPHeaders 是可信代理来源下默认按顺序采信的访客 IP 头：Cloudflare Tunnel 发 Cf-Connecting-IP，
// Caddy/Nginx 按文档配置发 X-Real-IP。X-Forwarded-For 的最左值可由客户端任意追加，不采信。
// 反代只会覆盖自己发的那个头，另一个会原样透传客户端伪造的值，所以应当用 -client-ip-header 指定只认哪一个。
var clientIPHeaders = []string{"Cf-Connecting-IP", "X-Real-IP"}

// ParseClientIPHeader 解析 -client-ip-header：空或 auto 返回空串（按 clientIPHeaders 的顺序采信），否则必须是其中之一。
func ParseClientIPHeader(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "auto") {
		return "", nil
	}
	for _, h := range clientIPHeaders {
		if strings.EqualFold(raw, h) {
			return h, nil
		}
	}
	return "", fmt.Errorf("无效的访客 IP 头 %q（可选 auto、%s）", raw, strings.Join(clientIPHeaders, "、"))
}

// headerIP 解析单个 IP 头，只接受一个合法 IP（IPv4 映射的 IPv6 归一成 IPv4，与直连来源同桶）。
// 同名头出现多次时分不清哪个是代理写的，不采信。
func headerIP(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 {
		return "", false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(values[0]))
	if err != nil || addr.Zone() != "" {
		return "", false
	}
	return addr.Unmap().String(), true
}

func (s *Server) fromTrustedProxy(host string) bool {
	if !s.opt.TrustProxy {
		return false
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range s.trustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// clientAddr 返回请求来源：只有开启 -trust-proxy 且 RemoteAddr 属于可信代理网段时，
// 才采信访客 IP 头：指定了 ClientIPHeader 就只认它，否则按 clientIPHeaders 的顺序取第一个合法的；都没有时退回 RemoteAddr。
// 经代理转发的请求一律不算回环（loopback 只看真实 RemoteAddr 且无转发头）。
func (s *Server) clientAddr(r *http.Request) clientAddr {
	host := remoteHost(r)
	if s.fromTrustedProxy(host) {
		headers := clientIPHeaders
		if s.opt.ClientIPHeader != "" {
			headers = []string{s.opt.ClientIPHeader}
		}
		for _, h := range headers {
			if ip, ok := headerIP(r, h); ok {
				return clientAddr{ip: ip}
			}
		}
	}
	return clientAddr{ip: host, loopback: isLoopbackIP(host) && !forwarded(r)}
}

// sameOrigin：带 Origin 头的写请求必须与 Host 一致，防 CSRF（配合 SameSite=Lax）。
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true // 非浏览器客户端（curl 等）不带 Origin，仍受会话 Cookie 约束
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// isHTTPS 判断请求是否经 HTTPS 到达。X-Forwarded-Proto 可由客户端任意伪造，
// 只有请求确实来自可信代理（开启 TrustProxy 且 RemoteAddr 属于可信网段）时才采信。
func isHTTPS(r *http.Request, fromTrustedProxy bool) bool {
	if r.TLS != nil {
		return true
	}
	return fromTrustedProxy && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// requestIsHTTPS 按真实来源判断是否采信 X-Forwarded-Proto，用于会话 Cookie 的 Secure 标记。
func (s *Server) requestIsHTTPS(r *http.Request) bool {
	return isHTTPS(r, s.fromTrustedProxy(remoteHost(r)))
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
	})
}

func requestHost(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	return config.NormalizeHost(addr)
}

func allowedHosts(cfg *config.Config) map[string]bool {
	hosts := map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}
	if cfg == nil {
		return hosts
	}
	listen := requestHost(cfg.Listen)
	if listen != "" && !net.ParseIP(listen).IsUnspecified() {
		hosts[listen] = true
	}
	for _, name := range cfg.AllowedHosts {
		if host := config.NormalizeHost(name); host != "" {
			hosts[host] = true
		}
	}
	return hosts
}

func hostAllowed(host string, allow map[string]bool) bool {
	host = config.NormalizeHost(host)
	if allow[host] {
		return true
	}
	// IP literals are safe to accept even when the service listens on all
	// interfaces. A rebinding page can only supply a DNS name as Host.
	return net.ParseIP(host) != nil
}

func publicListen(addr string) bool {
	host := requestHost(addr)
	return !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()
}
