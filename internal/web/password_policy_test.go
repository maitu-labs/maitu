package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestCheckNewPassword(t *testing.T) {
	for pw, want := range map[string]string{
		"short-one":            "至少 10 位",
		"  short-one  ":        "至少 10 位",
		"九个汉字也算不够长":            "至少 10 位",
		"1234567890":           "太常见",
		"PassWord123":          "太常见",
		"1qaz2wsx3edc":         "太常见",
		"woaini1314":           "太常见",
		"replacement-fixture":  "",
		"十个汉字的口令是可以的":          "",
		"rain on the tin roof": "",
	} {
		err := CheckNewPassword(pw)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q → %v, want %q", pw, err, want)
		}
	}
	if n := len(commonPasswords()); n < 500 || n > 1500 {
		t.Errorf("%d common passwords", n)
	}
	for pw := range commonPasswords() {
		if len(pw) < minPasswordChars || pw != strings.ToLower(pw) {
			t.Errorf("useless entry %q", pw)
		}
	}
}

// 新规则只管新设的口令：初始化和修改时拒绝弱口令，已有的短口令照常登录。
func TestPasswordPolicyAppliesOnlyToNewPasswords(t *testing.T) {
	h := New(Options{SetupToken: wp3SetupToken}, wp3Store(t), nil, nil).Handler()
	for _, pw := range []string{"short-one", "password123"} {
		body := `{"password":"` + pw + `","setupToken":"` + wp3SetupToken + `"}`
		if w := wp3Request(h, http.MethodPost, "/api/auth/setup", body, "203.0.113.9:5555", nil); w.Code != http.StatusBadRequest {
			t.Fatalf("setup with %q = %d %s", pw, w.Code, w.Body)
		}
	}
	s, h, _, _ := limitServer(t, Options{})
	s.checkPassword = func(_, pw []byte) error {
		if string(pw) != "old8char" {
			return http.ErrNoCookie
		}
		return nil
	}
	w := loginFrom(h, "203.0.113.70", `{"password":"old8char"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("existing short password = %d %s", w.Code, w.Body)
	}
	session := w.Result().Cookies()
	for _, pw := range []string{"short-one", "Qwerty12345"} {
		if w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"old8char","newPassword":"`+pw+`"}`, session, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("change to %q = %d %s", pw, w.Code, w.Body)
		}
	}
}
