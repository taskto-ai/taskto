package cliworker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func TestSignInURLTrusted(t *testing.T) {
	for _, tc := range []struct {
		cli     CLI
		url     string
		trusted bool
	}{
		{Claude, "https://claude.ai/login", true},
		{Claude, "https://console.anthropic.com/x", true},
		{Claude, "https://claude.ai@evil.example/", false},
		{Claude, "https://claude.ai.evil.example/", false},
		{Claude, "https://evilclaude.ai/", false},
		{Claude, "https://auth.openai.com/x", false},
		{Codex, "https://auth.openai.com/x", true},
		{Grok, "https://grok.com/x", true},
		{Claude, "https://claude.ai/login https://evil.example/", false},
		{Claude, "see https://claude.ai/login", false},
		{Claude, "https://claude.ai/login.", false},
		{Claude, "http://claude.ai/login", false},
		{Claude, "", false},
	} {
		if got := SignInURLTrusted(tc.cli, tc.url); got != tc.trusted {
			t.Errorf("%s %q: %v", tc.cli, tc.url, got)
		}
	}
}

func TestANodeLoginReplyIsCheckedAgainstTheAccountAsked(t *testing.T) {
	ok := LoginInfo{CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/x"}
	if err := ok.CheckNode(Claude, "2"); err != nil {
		t.Fatal(err)
	}
	for name, info := range map[string]LoginInfo{
		"another slot":                   {CLI: Claude, Slot: "3", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now()},
		"no slot":                        {CLI: Claude, State: LoginWaiting, NeedsCode: true, StartedAt: time.Now()},
		"another CLI":                    {CLI: Codex, Slot: "2", State: LoginWaiting, StartedAt: time.Now()},
		"no start time":                  {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true},
		"empty state":                    {CLI: Claude, Slot: "2", NeedsCode: true, StartedAt: time.Now()},
		"unknown state":                  {CLI: Claude, Slot: "2", State: "done", NeedsCode: true, StartedAt: time.Now()},
		"long link":                      {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/" + strings.Repeat("a", nodeMaxLoginURL)},
		"long code":                      {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), Code: strings.Repeat("A", nodeMaxLoginCode+1)},
		"long message":                   {CLI: Claude, Slot: "2", State: LoginFailed, NeedsCode: true, StartedAt: time.Now(), Message: strings.Repeat("a", nodeMaxLoginMessage+1)},
		"http link":                      {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "http://claude.ai/x"},
		"broken link":                    {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/%zz"},
		"no host":                        {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https:///x"},
		"a waiting sign-in with no link": {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now()},
		"a space":                        {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/x y"},
		"a tab":                          {CLI: Claude, Slot: "2", State: LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/x\ty"},
	} {
		if err := info.CheckNode(Claude, "2"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	codex := LoginInfo{CLI: Codex, Slot: "2", State: LoginWaiting, StartedAt: time.Now(), URL: "https://auth.openai.com/x", Code: "ABCD-EFGH"}
	if err := codex.CheckNode(Codex, "2"); err != nil {
		t.Fatal(err)
	}
	codex.NeedsCode = true
	if err := codex.CheckNode(Codex, "2"); err == nil {
		t.Error("a code form for a CLI that takes no code was accepted")
	}
	codex.NeedsCode, codex.Code = false, ""
	if err := codex.CheckNode(Codex, "2"); err == nil {
		t.Error("a waiting sign-in with no one-time code was accepted")
	}
}

func TestNodeLoginCallsRefuseWhatNeverRuns(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	c := NewRemoteWith(srv.Client())
	c.host = strings.TrimPrefix(srv.URL, "http://")
	a := cliowner.Account{User: 1, Identity: "id"}
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"start OpenCode": func() error { _, err := c.NodeStartLogin(ctx, a, OpenCode, ""); return err },
		"start shared":   func() error { _, err := c.NodeStartLogin(ctx, a, Claude, "s1"); return err },
		"poll bad slot":  func() error { _, err := c.NodeLogin(ctx, a, Claude, "x"); return err },
		"code":           func() error { return c.NodeSubmitLoginCode(ctx, a, "", "", "x") },
		"cancel":         func() error { return c.NodeCancelLogin(ctx, a, OpenCode, "") },
		"status":         func() error { _, err := c.NodeStatus(ctx, a, Claude, "s1"); return err },
	} {
		if err := call(); err == nil {
			t.Errorf("%s was sent", name)
		}
	}
	if hits != 0 {
		t.Fatalf("%d requests left", hits)
	}
}

func TestANodeStatusMethodIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"logged_in":true,"method":"` + strings.Repeat("a", nodeMaxLoginMethod+1) + `"}`))
	}))
	defer srv.Close()
	c := NewRemoteWith(srv.Client())
	c.host = strings.TrimPrefix(srv.URL, "http://")
	if _, err := c.NodeStatus(context.Background(), cliowner.Account{User: 1, Identity: "id"}, Claude, ""); err == nil {
		t.Fatal("an oversized method was accepted")
	}
}

func TestANodeStatusNeedsAnAnswer(t *testing.T) {
	var reply string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(reply)) }))
	defer srv.Close()
	c := NewRemoteWith(srv.Client())
	c.host = strings.TrimPrefix(srv.URL, "http://")
	a := cliowner.Account{User: 1, Identity: "id"}
	for _, bad := range []string{`null`, `{}`, `{"logged_in":null}`, `{"logged_in":"yes"}`, `[]`} {
		reply = bad
		if st, err := c.NodeStatus(context.Background(), a, Claude, ""); err == nil {
			t.Errorf("%s was read as %+v", bad, st)
		}
	}
	reply = `{"logged_in":false}`
	if st, err := c.NodeStatus(context.Background(), a, Claude, ""); err != nil || st.LoggedIn {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestOnlyAStrictRemoteRunsANodeLogin(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	c := NewRemote("/nonexistent")
	c.http = srv.Client()
	c.host = strings.TrimPrefix(srv.URL, "http://")
	a := cliowner.Account{User: 1, Identity: "id"}
	if _, err := c.NodeStartLogin(context.Background(), a, Claude, ""); err == nil {
		t.Fatal("a plain remote started a node login")
	}
	if _, err := c.NodeStatus(context.Background(), a, Claude, ""); err == nil || hits != 0 {
		t.Fatalf("a plain remote asked a node's status: %d requests", hits)
	}
}

func TestANodeLoginCodeIsCheckedBeforeItIsSent(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits++; w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	c := NewRemoteWith(srv.Client())
	c.host = strings.TrimPrefix(srv.URL, "http://")
	a := cliowner.Account{User: 1, Identity: "id"}
	for _, bad := range []string{"", "   ", "two words", "tab\there", strings.Repeat("a", 513), "café"} {
		if err := c.NodeSubmitLoginCode(context.Background(), a, Claude, "", bad); !errors.Is(err, ErrBadCode) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if hits != 0 {
		t.Fatalf("%d bad codes were sent", hits)
	}
	if err := c.NodeSubmitLoginCode(context.Background(), a, Claude, "", " good-code "); err != nil || hits != 1 {
		t.Fatalf("%v, %d", err, hits)
	}
}

func TestANodeHealthNeedsItsCLIList(t *testing.T) {
	h := NodeHealth{Version: "v1", Protocol: 1, Boot: "b1"}
	if err := h.Check(); err == nil {
		t.Fatal("a health with no CLI list was accepted")
	}
	h.CLIs = map[CLI]NodeCLI{}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
}
