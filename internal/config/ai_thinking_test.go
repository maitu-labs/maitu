package config

import (
	"strings"
	"testing"
)

func TestAIThinkingNormalizes(t *testing.T) {
	a := DefaultAI()
	if a.Thinking != "off" {
		t.Fatalf("default thinking = %q", a.Thinking)
	}
	a.Thinking = ""
	if err := a.Normalize(); err != nil || a.Thinking != "off" {
		t.Fatalf("empty thinking = %q %v", a.Thinking, err)
	}
	a.Thinking = " HIGH "
	if err := a.Normalize(); err != nil || a.Thinking != "high" {
		t.Fatalf("thinking = %q %v", a.Thinking, err)
	}
	a.Thinking = "max"
	if err := a.Normalize(); err == nil {
		t.Fatal("unknown level accepted")
	}
}

func TestAIExtraBodyValidation(t *testing.T) {
	if m, err := ParseAIExtraBody("  "); m != nil || err != nil {
		t.Fatalf("empty = %v %v", m, err)
	}
	if m, err := ParseAIExtraBody(`{"enable_thinking": false, "top_k": 20}`); err != nil || m["top_k"] != float64(20) {
		t.Fatalf("ok body = %v %v", m, err)
	}
	for _, bad := range []string{`[1,2]`, `"x"`, `null`, `{bad`, `{"model":"x"}`, `{"messages":[]}`, `{"tools":[]}`, `{"stream":true}`, `{"max_tokens":1}`, `{"a":"` + strings.Repeat("x", AIExtraBodyMax) + `"}`} {
		if _, err := ParseAIExtraBody(bad); err == nil {
			t.Errorf("accepted %.40s", bad)
		}
	}
	a := DefaultAI()
	a.ExtraBody = `{"model":"x"}`
	if err := a.Normalize(); err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("normalize err = %v", err)
	}
}
