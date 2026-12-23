package pmarket

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/blake2b"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "minisign", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 样本由 minisign 2.0.1 命令行生成：minisign -G -E -W；-S（预哈希 ED）与 -S -l（老格式 Ed）。私钥未入库。
func TestMinisignVerifiesCLISamples(t *testing.T) {
	pub, err := ParseMinisignPublicKey(string(readFixture(t, "test.pub")))
	if err != nil {
		t.Fatal(err)
	}
	if got := pub.KeyIDHex(); got != "66C78D40A78590D4" {
		t.Fatalf("keyID = %s", got)
	}
	data := readFixture(t, "registry.json")
	for _, tc := range []struct{ sig, comment string }{
		{"registry.json.minisig", "serial:7"},
		{"registry.json.legacy.minisig", "serial:7 legacy"},
	} {
		_, comment, err := VerifyMinisign([]MinisignPublicKey{pub}, data, readFixture(t, tc.sig))
		if err != nil {
			t.Fatalf("%s: %v", tc.sig, err)
		}
		if comment != tc.comment {
			t.Fatalf("%s: trusted comment = %q", tc.sig, comment)
		}
		// 改一个字节必须失败。
		tampered := bytes.Replace(data, []byte(`"serial":7`), []byte(`"serial":8`), 1)
		if _, _, err := VerifyMinisign([]MinisignPublicKey{pub}, tampered, readFixture(t, tc.sig)); err == nil {
			t.Fatalf("%s: tampered data verified", tc.sig)
		}
		// 改 trusted comment 必须失败（全局签名）。
		sig := bytes.Replace(readFixture(t, tc.sig), []byte("trusted comment: serial:7"), []byte("trusted comment: serial:9"), 1)
		if _, _, err := VerifyMinisign([]MinisignPublicKey{pub}, data, sig); err == nil || !strings.Contains(err.Error(), "trusted comment") {
			t.Fatalf("%s: tampered trusted comment: %v", tc.sig, err)
		}
	}
	// CRLF 换行（Windows 检出）不影响验签。
	crlf := bytes.ReplaceAll(readFixture(t, "registry.json.minisig"), []byte("\n"), []byte("\r\n"))
	if _, _, err := VerifyMinisign([]MinisignPublicKey{pub}, data, crlf); err != nil {
		t.Fatalf("CRLF signature: %v", err)
	}
}

func TestMinisignRejectsWrongKeyAndPostQuantum(t *testing.T) {
	data := readFixture(t, "registry.json")
	other, _ := testMinisignKey(t)
	if _, _, err := VerifyMinisign([]MinisignPublicKey{other}, data, readFixture(t, "registry.json.minisig")); err == nil || !strings.Contains(err.Error(), "信任列表") {
		t.Fatalf("wrong key: %v", err)
	}
	if _, _, err := VerifyMinisign(nil, data, readFixture(t, "registry.json.minisig")); err == nil {
		t.Fatal("verified without keys")
	}
	if _, err := ParseMinisignPublicKey(string(readFixture(t, "pq.pub"))); err == nil || !strings.Contains(err.Error(), "-E") {
		t.Fatalf("SLH-DSA pubkey: %v", err)
	}
	pub, _ := ParseMinisignPublicKey(string(readFixture(t, "test.pub")))
	if _, _, err := VerifyMinisign([]MinisignPublicKey{pub}, data, readFixture(t, "registry.json.minisig2")); err == nil {
		t.Fatal("accepted a .minisig2 signature")
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString([]byte("Ed short"))} {
		if _, err := ParseMinisignPublicKey(bad); err == nil {
			t.Fatalf("accepted pubkey %q", bad)
		}
	}
}

func TestOfficialPublicKeysParse(t *testing.T) {
	if len(OfficialPublicKeys()) != len(officialPublicKeys) {
		t.Fatal("内置官方公钥里有无法解析的条目")
	}
	if len(officialPublicKeys) > 2 {
		t.Fatal("最多同时内置 2 把官方公钥")
	}
}

// ---- 测试用签名工具：按 minisign 格式签名，用于防回放、篡改等动态用例 ----

type testSigner struct {
	keyID [minisignKeyIDLen]byte
	priv  ed25519.PrivateKey
}

func testMinisignKey(t *testing.T) (MinisignPublicKey, testSigner) {
	t.Helper()
	pubKey, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var s testSigner
	if _, err := rand.Read(s.keyID[:]); err != nil {
		t.Fatal(err)
	}
	s.priv = priv
	return MinisignPublicKey{KeyID: s.keyID, Key: pubKey}, s
}

func (s testSigner) pubLine() string {
	raw := append([]byte("Ed"), s.keyID[:]...)
	raw = append(raw, s.priv.Public().(ed25519.PublicKey)...)
	return base64.StdEncoding.EncodeToString(raw)
}

func (s testSigner) sign(data []byte, comment string) []byte {
	h := blake2b.Sum512(data)
	sig := ed25519.Sign(s.priv, h[:])
	raw := append(append([]byte("ED"), s.keyID[:]...), sig...)
	global := ed25519.Sign(s.priv, append(append([]byte(nil), sig...), comment...))
	return []byte("untrusted comment: test\n" + base64.StdEncoding.EncodeToString(raw) + "\ntrusted comment: " + comment + "\n" + base64.StdEncoding.EncodeToString(global) + "\n")
}

func TestMinisignTestSignerRoundTrip(t *testing.T) {
	_, s := testMinisignKey(t)
	pub, err := ParseMinisignPublicKey(s.pubLine())
	if err != nil {
		t.Fatal(err)
	}
	if _, c, err := VerifyMinisign([]MinisignPublicKey{pub}, []byte("x"), s.sign([]byte("x"), "c")); err != nil || c != "c" {
		t.Fatalf("round trip: %q %v", c, err)
	}
}

// OfficialPublicKeys 会悄悄跳过解析不了的条目，所以这里要断言把数和密钥 ID，不能只看编译通过。
func TestOfficialKeyID(t *testing.T) {
	keys := OfficialPublicKeys()
	if len(keys) != 1 || len(officialPublicKeys) != 1 || keys[0].KeyIDHex() != "FE15898B30F1F254" {
		t.Fatalf("official keys = %+v（内置 %d 条）", keys, len(officialPublicKeys))
	}
}
