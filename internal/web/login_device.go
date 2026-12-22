package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// 登录成功过的设备：登录成功时在浏览器里放一个长期随机标识，服务端只存哈希。
// 带着有效标识的登录请求走单独名额，全站被人试口令时不用和外人一起排队。它只影响排队，不能代替口令；
// 伪造、过期、已作废的标识一律当作没有。
const (
	deviceCookie   = "mt_device"
	deviceTTL      = 180 * 24 * time.Hour
	deviceMax      = 10 // 最多记住多少台设备
	deviceMaxFails = 20 // 带着同一标识累计输错多少次（登录成功清零）就作废它，防标识被盗用后慢慢试
)

// deviceCookieValue 只随登录请求发送：Path 收窄到登录接口，SameSite=Strict，且只经 HTTPS（或本机地址）传输。
func deviceCookieValue(token string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: deviceCookie, Value: token, Path: "/api/auth/login", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
}

// deviceToken 取出格式正确的设备标识，不代表它有效。
func deviceToken(r *http.Request) string {
	c, err := r.Cookie(deviceCookie)
	if err != nil || len(c.Value) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(c.Value); err != nil {
		return ""
	}
	return c.Value
}

// knownDevice 返回请求带着的有效设备标识；没有、伪造或过期时返回空串。
func (s *Server) knownDevice(r *http.Request) string {
	token := deviceToken(r)
	if token == "" {
		return ""
	}
	if ok, err := s.store.LoginDeviceValid(r.Context(), token, s.now()); err != nil || !ok {
		return ""
	}
	return token
}

// deviceKey 是按设备计数与排队的键（不在内存里留标识原文）。
func deviceKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "device|" + hex.EncodeToString(sum[:])
}

// rememberDevice 在口令校验通过后调用：已有有效标识就顺延，否则发一个新的。失败只记日志，不影响登录。
func (s *Server) rememberDevice(w http.ResponseWriter, r *http.Request) {
	if !s.deviceCookieUsable(r) {
		return
	}
	ctx, now := context.WithoutCancel(r.Context()), s.now()
	token := deviceToken(r)
	if token != "" {
		ok, err := s.store.RenewLoginDevice(ctx, token, now, deviceTTL)
		if err != nil {
			log.Printf("更新登录设备标识失败：%v", err)
			return
		}
		if !ok {
			token = ""
		}
	}
	if token == "" {
		token = newToken()
		if err := s.store.AddLoginDevice(ctx, token, now, deviceTTL, deviceMax); err != nil {
			log.Printf("保存登录设备标识失败：%v", err)
			return
		}
	}
	http.SetCookie(w, deviceCookieValue(token, int(deviceTTL.Seconds())))
}

// deviceCookieUsable 判断浏览器会不会保存 Secure Cookie：HTTPS，或经本机地址访问（浏览器视为可信）。
// 局域网明文访问时不发，免得每次登录都留下一条永远用不上的记录。
func (s *Server) deviceCookieUsable(r *http.Request) bool {
	if s.requestIsHTTPS(r) {
		return true
	}
	host := requestHost(r.Host)
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}
