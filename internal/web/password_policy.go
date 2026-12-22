package web

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
)

// minPasswordChars 是新设口令的最少字符数。只管以后新设或修改的口令，已有口令照常登录。
const minPasswordChars = 10

//go:embed common_passwords.txt
var commonPasswordsText string

var commonPasswords = sync.OnceValue(func() map[string]bool {
	set := map[string]bool{}
	for line := range strings.Lines(commonPasswordsText) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			set[line] = true
		}
	}
	return set
})

// CheckNewPassword 校验新设的口令：至少 minPasswordChars 个字符，且不在常见口令表里（不分大小写）。
func CheckNewPassword(pw string) error {
	pw = strings.TrimSpace(pw)
	if utf8.RuneCountInString(pw) < minPasswordChars {
		return fmt.Errorf("口令至少 %d 位", minPasswordChars)
	}
	if commonPasswords()[strings.ToLower(pw)] {
		return errors.New("这个口令太常见，容易被猜到，请换一个")
	}
	return nil
}
