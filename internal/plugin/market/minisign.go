package pmarket

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/blake2b"
)

// minisign（Ed25519）公钥与签名解析、验签。格式见 https://jedisct1.github.io/minisign/ ：
//
//	公钥：base64( "Ed" | keyID[8] | pubkey[32] )
//	签名文件：
//	  untrusted comment: ...
//	  base64( alg[2] | keyID[8] | sig[64] )        alg = "ED"（先 BLAKE2b-512 预哈希，默认）或 "Ed"（老格式，直接签原文）
//	  trusted comment: ...
//	  base64( globalSig[64] )                      签的是 sig[64] | trusted comment 文本
//
// minisign 2.0 默认的 SLH-DSA 密钥（minisign2.pub / .minisig2）不在支持范围内：生成密钥须用 `minisign -G -E`。

const (
	minisignKeyIDLen = 8
	trustedPrefix    = "trusted comment: "
	untrustedPrefix  = "untrusted comment:"
)

// MinisignPublicKey 是一把 minisign Ed25519 公钥。
type MinisignPublicKey struct {
	KeyID [minisignKeyIDLen]byte
	Key   ed25519.PublicKey
}

// KeyIDHex 按 minisign 命令行的显示习惯返回大写十六进制 keyID（字节序反转后显示）。
func (k MinisignPublicKey) KeyIDHex() string {
	var rev [minisignKeyIDLen]byte
	for i := range k.KeyID {
		rev[i] = k.KeyID[minisignKeyIDLen-1-i]
	}
	return strings.ToUpper(hex.EncodeToString(rev[:]))
}

// ParseMinisignPublicKey 接受整份 .pub 文件内容，或只有 base64 那一行。
func ParseMinisignPublicKey(text string) (MinisignPublicKey, error) {
	var line string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, untrustedPrefix) {
			continue
		}
		line = l
		break
	}
	if line == "" {
		return MinisignPublicKey{}, errors.New("公钥为空")
	}
	raw, err := base64.StdEncoding.DecodeString(line)
	if err != nil {
		return MinisignPublicKey{}, errors.New("公钥不是有效的 base64")
	}
	if len(raw) != 2+minisignKeyIDLen+ed25519.PublicKeySize || raw[0] != 'E' || raw[1] != 'd' {
		if bytes.HasPrefix(raw, []byte("SL")) || strings.HasPrefix(line, "U0") {
			return MinisignPublicKey{}, errors.New("这是 minisign 2.0 的 SLH-DSA 公钥，暂只支持 Ed25519 公钥（生成时用 minisign -G -E）")
		}
		return MinisignPublicKey{}, errors.New("不是 minisign Ed25519 公钥")
	}
	var k MinisignPublicKey
	copy(k.KeyID[:], raw[2:2+minisignKeyIDLen])
	k.Key = ed25519.PublicKey(append([]byte(nil), raw[2+minisignKeyIDLen:]...))
	return k, nil
}

// minisignSignature 是解析后的 .minisig 文件。
type minisignSignature struct {
	Prehashed      bool
	KeyID          [minisignKeyIDLen]byte
	Sig            []byte
	TrustedComment string
	GlobalSig      []byte
}

func parseMinisignSignature(text []byte) (minisignSignature, error) {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(string(text), "\r", ""), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 4 {
		return minisignSignature{}, errors.New("签名文件格式不对（应为 4 行）")
	}
	if !strings.HasPrefix(lines[0], untrustedPrefix) {
		return minisignSignature{}, errors.New("签名文件缺少 untrusted comment 行")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil {
		return minisignSignature{}, errors.New("签名不是有效的 base64")
	}
	if len(raw) != 2+minisignKeyIDLen+ed25519.SignatureSize {
		return minisignSignature{}, errors.New("不是 minisign Ed25519 签名（minisign 2.0 的 .minisig2 暂不支持）")
	}
	var s minisignSignature
	switch string(raw[:2]) {
	case "ED":
		s.Prehashed = true
	case "Ed":
	default:
		return minisignSignature{}, fmt.Errorf("未知的签名算法标记 %q", raw[:2])
	}
	copy(s.KeyID[:], raw[2:2+minisignKeyIDLen])
	s.Sig = raw[2+minisignKeyIDLen:]
	if !strings.HasPrefix(lines[2], trustedPrefix) {
		return minisignSignature{}, errors.New("签名文件缺少 trusted comment 行")
	}
	s.TrustedComment = strings.TrimPrefix(lines[2], trustedPrefix)
	if s.GlobalSig, err = base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3])); err != nil || len(s.GlobalSig) != ed25519.SignatureSize {
		return minisignSignature{}, errors.New("签名文件的全局签名无效")
	}
	return s, nil
}

// VerifyMinisign 用给定公钥（任一把匹配即可）校验 data 的 minisign 签名，返回命中的公钥与 trusted comment。
// 同时校验文件签名和覆盖 trusted comment 的全局签名；keyID 不符的公钥直接跳过。
func VerifyMinisign(keys []MinisignPublicKey, data, sigFile []byte) (MinisignPublicKey, string, error) {
	if len(keys) == 0 {
		return MinisignPublicKey{}, "", errors.New("没有可用的验签公钥")
	}
	sig, err := parseMinisignSignature(sigFile)
	if err != nil {
		return MinisignPublicKey{}, "", err
	}
	msg := data
	if sig.Prehashed {
		h := blake2b.Sum512(data)
		msg = h[:]
	}
	for _, k := range keys {
		if k.KeyID != sig.KeyID {
			continue
		}
		if !ed25519.Verify(k.Key, msg, sig.Sig) {
			return k, "", errors.New("签名校验失败：索引内容与签名不符")
		}
		global := append(append([]byte(nil), sig.Sig...), sig.TrustedComment...)
		if !ed25519.Verify(k.Key, global, sig.GlobalSig) {
			return k, "", errors.New("签名校验失败：trusted comment 被改动")
		}
		return k, sig.TrustedComment, nil
	}
	return MinisignPublicKey{}, "", errors.New("签名所用密钥不在信任列表里")
}

// encodeMinisignPublicKey 返回公钥的标准 base64 行（与 .pub 文件第二行一致）。
func encodeMinisignPublicKey(k MinisignPublicKey) string {
	raw := append([]byte("Ed"), k.KeyID[:]...)
	return base64.StdEncoding.EncodeToString(append(raw, k.Key...))
}
