package cliworker

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func loginOf(cli CLI, state LoginState, link, code, message string) LoginInfo {
	return LoginInfo{CLI: cli, Slot: "2", State: state, URL: link, Code: code, NeedsCode: cli == Claude, Message: message, StartedAt: loginStarted}
}

func TestEveryReplyOfANodeLoginIsShowable(t *testing.T) {
	good := "https://claude.ai/login"
	long := "https://claude.ai/" + strings.Repeat("a", nodeMaxLoginURL)
	edge := "https://claude.ai/" + strings.Repeat("a", nodeMaxLoginURL-len("https://claude.ai/")-1) + "\xff"
	cases := []struct {
		name   string
		in     LoginInfo
		state  LoginState
		url    string
		code   string
		failed bool
	}{
		{"claude waiting", loginOf(Claude, LoginWaiting, good, "", ""), LoginWaiting, good, "", false},
		{"codex waiting", loginOf(Codex, LoginWaiting, good, "AB12-CD34", ""), LoginWaiting, good, "AB12-CD34", false},
		{"starting without a challenge", loginOf(Grok, LoginStarting, "", "", ""), LoginStarting, "", "", false},
		{"link too long", loginOf(Claude, LoginWaiting, long, "", ""), LoginFailed, "", "", true},
		{"link not https", loginOf(Claude, LoginWaiting, "http://claude.ai/x", "", ""), LoginFailed, "", "", true},
		{"a space in the path", loginOf(Claude, LoginWaiting, "https://claude.ai/a b", "", ""), LoginFailed, "", "", true},
		{"an ascii space", loginOf(Claude, LoginWaiting, "https://claude.ai/a b", "", ""), LoginFailed, "", "", true},
		{"no host", loginOf(Claude, LoginWaiting, "https:///x", "", ""), LoginFailed, "", "", true},
		{"an invalid byte at the limit", loginOf(Claude, LoginWaiting, edge, "", ""), LoginFailed, "", "", true},
		{"code too long", loginOf(Codex, LoginWaiting, good, strings.Repeat("A", nodeMaxLoginCode+1), ""), LoginFailed, "", "", true},
		{"code not text", loginOf(Codex, LoginWaiting, good, "AB\xff", ""), LoginFailed, "", "", true},
		{"codex waiting without a code", loginOf(Codex, LoginWaiting, good, "", ""), LoginFailed, "", "", true},
		{"claude waiting without a link", loginOf(Claude, LoginWaiting, "", "", ""), LoginFailed, "", "", true},
		{"failed keeps no bad link", loginOf(Claude, LoginFailed, "http://x", "", "no"), LoginFailed, "", "", false},
		{"expired keeps no bad link", loginOf(Codex, LoginExpired, long, strings.Repeat("A", 300), "no"), LoginExpired, "", "", false},
		{"cancelled keeps no bad link", loginOf(Grok, LoginCancelled, edge, "AB\xff", ""), LoginCancelled, "", "", false},
		{"connected keeps a good link", loginOf(Claude, LoginConnected, good, "", ""), LoginConnected, good, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := showableLogin(tc.in)
			if got.State != tc.state || got.URL != tc.url || got.Code != tc.code {
				t.Fatalf("got %+v", got)
			}
			if tc.failed && got.Message != loginNotShown {
				t.Fatalf("message = %q", got.Message)
			}
			if err := got.CheckNode(tc.in.CLI, tc.in.Slot); err != nil {
				t.Fatalf("the strict client refuses it: %v", err)
			}
		})
	}
}

func TestANodeLoginMessageIsCutOnATextBoundary(t *testing.T) {
	got := showableLogin(loginOf(Claude, LoginFailed, "", "", strings.Repeat("é", nodeMaxLoginMessage)+"\xff"))
	if len(got.Message) > nodeMaxLoginMessage || !utf8.ValidString(got.Message) {
		t.Fatalf("message of %d bytes, valid %v", len(got.Message), utf8.ValidString(got.Message))
	}
	if err := got.CheckNode(Claude, "2"); err != nil {
		t.Fatal(err)
	}
}

func TestANodeStatusMethodIsCutOnATextBoundary(t *testing.T) {
	for _, method := range []string{strings.Repeat("é", 100), strings.Repeat("a", 65), "ok\xff" + strings.Repeat("é", 40)} {
		got := statusReply(AuthStatus{Method: method})
		if got.LoggedIn == nil || *got.LoggedIn || len(got.Method) > nodeMaxLoginMethod || !utf8.ValidString(got.Method) {
			t.Fatalf("method %q -> %+v", method, got)
		}
	}
}
