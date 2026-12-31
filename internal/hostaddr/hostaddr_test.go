package hostaddr

import (
	"strings"
	"testing"
)

func TestAcceptsOneNameHoweverItIsWritten(t *testing.T) {
	others, err := ParseList(" Tasks.Example.net , tasks.example.org:8443,[2001:db8::5],tasks.example.net")
	if err != nil || len(others) != 3 {
		t.Fatalf("%v, %v", others, err)
	}
	own := Own("https://München.example", others)
	for host, want := range map[string]bool{
		"xn--mnchen-3ya.example":      true,
		"XN--MNCHEN-3YA.example.":     true,
		"münchen.example:443":         true,
		"münchen.example:0443":        true,
		"münchen.example:80":          true,
		"münchen.example:8443":        false,
		"tasks.example.net":           true,
		"tasks.example.net:8443":      false,
		"tasks.example.org:8443":      true,
		"tasks.example.org":           false,
		"[2001:DB8:0::5]":             true,
		"[2001:db8::5]:443":           true,
		"[2001:db8::6]":               false,
		"localhost":                   true,
		"LOCALHOST.:9":                true,
		"127.8.8.8:1":                 true,
		"[::1]":                       true,
		"[::ffff:127.0.0.1]:8080":     true,
		"localhost.example":           false,
		"127.0.0.1.example":           false,
		"0.0.0.0":                     false,
		"192.0.2.1":                   false,
		"":                            false,
		"user@xn--mnchen-3ya.example": false,
		"xn--mnchen-3ya.example/x":    false,
		"münchen.example:x":           false,
		"münchen.example:70000":       false,
	} {
		if got := own.Accepts(host); got != want {
			t.Errorf("Accepts(%q) = %v", host, got)
		}
	}
}

func TestAPortInThePublicURLIsPartOfTheAddress(t *testing.T) {
	own := Own("https://tasks.example.com:8443", nil)
	for host, want := range map[string]bool{"tasks.example.com:8443": true, "tasks.example.com": false, "tasks.example.com:443": false} {
		if got := own.Accepts(host); got != want {
			t.Errorf("Accepts(%q) = %v", host, got)
		}
	}
}

func TestParseListTakesExactNamesOnly(t *testing.T) {
	for _, bad := range []string{"*.example.com", "https://tasks.example.com", "tasks.example.com/x", "a b", "-x.example", "tasks.example.com:0", "tasks.example.com:x", "a\nb",
		"x.example?", strings.Repeat("a", 400)} {
		if list, err := ParseList(bad); err == nil {
			t.Errorf("%q gave %v", bad, list)
		}
	}
	var many []string
	for i := range maxNames + 1 {
		many = append(many, strings.Repeat("a", i+1)+".example")
	}
	if _, err := ParseList(strings.Join(many, ",")); err == nil {
		t.Error("too many names are accepted")
	}
	if list, err := ParseList(" , "); err != nil || list != nil {
		t.Errorf("blank gave %v, %v", list, err)
	}
	if own := Own("", List{{Host: "x.example"}}); own != nil {
		t.Errorf("with no public URL: %v", own)
	}
}

func TestStringLeavesOutADefaultPort(t *testing.T) {
	for in, want := range map[string]string{"A.example:443": "a.example", "a.example": "a.example", "a.example:8080": "a.example:8080", "[2001:db8::1]": "[2001:db8::1]", "[2001:db8::1]:81": "[2001:db8::1]:81"} {
		if a, ok := Parse(in); !ok || a.String() != want {
			t.Errorf("%q = %q", in, a.String())
		}
	}
}
