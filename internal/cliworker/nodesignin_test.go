//go:build unix

package cliworker_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func scriptedNode(t *testing.T, script string, tune func(*cliworker.Config)) (*nodeHarness, *nodeAPI) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) {
		cfg.Bins[cliworker.Claude] = bin
		cfg.StopGrace = time.Second
		if tune != nil {
			tune(cfg)
		}
	})
	return h, newNodeAPI(t, h)
}

const (
	showsALink = "echo https://claude.ai/login\n"
	loginThen  = `if [ "$2" = login ]; then ` + "echo https://claude.ai/login; exit 0; fi\n"
)

func TestNodeLoginSaysWhyItFailedOnlyOnItsOwnRoute(t *testing.T) {
	for name, tc := range map[string]struct {
		script  string
		timeout time.Duration
		tune    func(*cliworker.Config)
		state   cliworker.LoginState
		reason  cliworker.LoginReason
	}{
		"the helper is missing":         {tune: func(c *cliworker.Config) { c.Helper = "/nowhere/taskto" }, state: cliworker.LoginFailed, reason: cliworker.LoginNotStarted},
		"a link nobody can show":        {script: "echo https://claude.ai/" + strings.Repeat("a", 2100) + "\nread code\n", state: cliworker.LoginFailed, reason: cliworker.LoginLinkNotRecognised},
		"no link until the time is up":  {script: "echo choose a theme\nread answer\n", timeout: time.Second, state: cliworker.LoginExpired, reason: cliworker.LoginLinkNotRecognised},
		"the CLI refuses":               {script: showsALink + "echo a-private-word\nexit 1\n", state: cliworker.LoginFailed, reason: cliworker.LoginCLIRefused},
		"a link nobody used in time":    {script: showsALink + "read code\n", timeout: time.Second, state: cliworker.LoginExpired, reason: cliworker.LoginTimedOut},
		"finished but not signed in":    {script: loginThen + `echo '{"loggedIn":false}'` + "\n", state: cliworker.LoginFailed, reason: cliworker.LoginNotSignedIn},
		"finished with a broken status": {script: loginThen + "echo a-private-word\n", state: cliworker.LoginFailed, reason: cliworker.LoginStatusUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.timeout > 0 {
				t.Cleanup(cliworker.SetLoginTimeoutForTest(tc.timeout))
			}
			_, n := scriptedNode(t, tc.script, tc.tune)
			info := n.startLogin(t, cliworker.Claude, "")
			attempt := cliworker.AttemptOf(info.StartedAt)
			info = n.loginState(t, cliworker.Claude, "", attempt, tc.state)
			if info.Reason != "" {
				t.Fatalf("the poll an older server parses strictly carries a reason: %+v", info)
			}
			reason, err := n.client.NodeLoginReason(t.Context(), nacct(1), cliworker.Claude, "", attempt)
			if err != nil || reason != tc.reason {
				t.Fatalf("reason = %q, %v; want %q", reason, err, tc.reason)
			}
		})
	}
}

func TestTheReasonRouteIsThePairedAccountsAndItsAttempts(t *testing.T) {
	_, n := scriptedNode(t, showsALink+"exit 1\n", nil)
	attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)
	n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginFailed)
	if _, err := n.client.NodeLoginReason(t.Context(), nacct(2), cliworker.Claude, "", attempt); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("another account: %v", err)
	}
	if _, err := n.client.NodeLoginReason(t.Context(), nacct(1), cliworker.Claude, "", attempt+1); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("another attempt: %v", err)
	}
	if _, err := n.client.NodeLoginReason(t.Context(), nacct(1), cliworker.Claude, "", 0); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("no attempt: %v", err)
	}
}

func signInOn(h *nodeHarness, cli cliworker.CLI, number int) cliworker.NodeSignIn {
	return cliworker.NodeSignIn{State: h.state, Path: "/usr/bin:/bin", Bin: h.fakes[string(cli)], CLI: cli, Number: number}
}

func typed(t *testing.T, text string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSigningInOnTheComputerConnectsTheAccountTheWorkerAsksAbout(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.prep(t, cliworker.Claude, "2", clitest.Scenario{})
	s := signInOn(h, cliworker.Claude, 2)
	s.Stdin = typed(t, clitest.GoodCode+"\n")
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, "2"); err != nil || !st.LoggedIn {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, ""); err != nil || st.LoggedIn {
		t.Fatalf("the first account = %+v, %v", st, err)
	}
}

func TestSigningInOnTheComputerReportsACLIThatRefuses(t *testing.T) {
	h := newNode(t, nil)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	s := signInOn(h, cliworker.Claude, 1)
	s.Stdin = typed(t, "wrong\n")
	if err := s.Run(); !errors.Is(err, cliworker.ErrSignInUnfinished) {
		t.Fatalf("err = %v", err)
	}
}

func TestSigningInOnTheComputerGivesTheCLIAClosedEnvironment(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "planted")
	t.Setenv("TASKTO_ANYTHING", "planted")
	h := newNode(t, nil)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	s := signInOn(h, cliworker.Claude, 1)
	s.Term, s.Stdin = "xterm-256color", typed(t, clitest.GoodCode+"\n")
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	calls := clitest.AuthCalls(t, dir)
	if len(calls) != 1 || !slices.Equal(calls[0].Args, []string{"auth", "login", "--claudeai"}) {
		t.Fatalf("calls = %+v", calls)
	}
	var names []string
	for _, v := range calls[0].Env {
		name, value, _ := strings.Cut(v, "=")
		names = append(names, name)
		if value == "planted" || (name == "CLAUDE_CONFIG_DIR" && value != dir) {
			t.Errorf("%s", v)
		}
	}
	slices.Sort(names)
	want := []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CONFIG_DIR", "DISABLE_AUTOUPDATER", "DISABLE_TELEMETRY", "HOME", "LANG", "PATH", "TERM", "TMPDIR"}
	if !slices.Equal(names, want) {
		t.Fatalf("the environment is %q", names)
	}
}

func TestSigningInOnTheComputerTakesOnlyATerminalsNameFromTheTerminal(t *testing.T) {
	h := newNode(t, nil)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	for _, term := range []string{"", "../../etc", "xterm;id", "a b", strings.Repeat("x", 65)} {
		s := signInOn(h, cliworker.Claude, 1)
		s.Term, s.Stdin = term, typed(t, clitest.GoodCode+"\n")
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
	}
	calls := clitest.AuthCalls(t, dir)
	for _, call := range calls {
		if slices.ContainsFunc(call.Env, func(v string) bool { return strings.HasPrefix(v, "TERM=") }) {
			t.Errorf("env = %q", call.Env)
		}
	}
	if len(calls) != 5 {
		t.Fatalf("%d CLI runs", len(calls))
	}
}

func TestSigningInOnTheComputerGainsNoPrivileges(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("no_new_privs is Linux's")
	}
	h := newNode(t, nil)
	h.w.NodeHomeForTest(1)
	out := filepath.Join(t.TempDir(), "status")
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ngrep NoNewPrivs /proc/self/status > "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := signInOn(h, cliworker.Claude, 1)
	s.Bin = bin
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || strings.Join(strings.Fields(string(got)), " ") != "NoNewPrivs: 1" {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestTwoSignInsOfOneAccountNeverOverlap(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	second := h.prep(t, cliworker.Claude, "2", clitest.Scenario{})
	attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)

	if err := signInOn(h, cliworker.Claude, 1).Run(); !errors.Is(err, cliworker.ErrLoginInProgress) {
		t.Fatalf("the command beside the web's sign-in: %v", err)
	}
	if got := authCalls(t, dir); len(got) != 1 {
		t.Fatalf("CLI runs = %q", got)
	}
	other := signInOn(h, cliworker.Claude, 2)
	other.Stdin = typed(t, clitest.GoodCode+"\n")
	if err := other.Run(); err != nil {
		t.Fatalf("another account: %v", err)
	}
	if err := n.client.NodeCancelLogin(t.Context(), nacct(1), cliworker.Claude, "", attempt); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cancelled sign-in to free the account", func() bool {
		after := signInOn(h, cliworker.Claude, 1)
		after.Stdin = typed(t, clitest.GoodCode+"\n")
		return !errors.Is(after.Run(), cliworker.ErrLoginInProgress)
	})

	stdin, answer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = answer.Close() })
	held := signInOn(h, cliworker.Claude, 2)
	held.Stdin = stdin
	ran := make(chan error, 1)
	before := len(authCalls(t, second))
	go func() { ran <- held.Run() }()
	eventually(t, "the command to run its CLI", func() bool { return len(authCalls(t, second)) > before })
	if _, err := n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Claude, "2"); !errors.Is(err, cliworker.ErrLoginInProgress) {
		t.Fatalf("the web's sign-in beside the command: %v", err)
	}
	if _, err := io.WriteString(answer, clitest.GoodCode+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	n.startLogin(t, cliworker.Claude, "2")
}

func TestSigningInOnTheComputerRefusesRootAndWhatIsNotOnTheList(t *testing.T) {
	h := newNode(t, nil)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	for name, tc := range map[string]struct {
		cli    cliworker.CLI
		number int
		want   error
	}{
		"an unknown CLI":           {"sh", 1, cliworker.ErrSignInCLI},
		"one that stays on server": {cliworker.Antigravity, 1, cliworker.ErrSignInCLI},
		"account zero":             {cliworker.Claude, 0, cliworker.ErrSignInNumber},
		"account ten":              {cliworker.Claude, 10, cliworker.ErrSignInNumber},
	} {
		if err := signInOn(h, tc.cli, tc.number).Run(); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Cleanup(cliworker.SetSignInUIDForTest(0))
	if err := signInOn(h, cliworker.Claude, 1).Run(); !errors.Is(err, cliworker.ErrSignInAsRoot) {
		t.Errorf("as root: %v", err)
	}
	if got := authCalls(t, dir); len(got) != 0 {
		t.Fatalf("CLI runs = %q", got)
	}
}

func TestSigningInOnAComputerThatStoresNoAccountSaysToConnectFirst(t *testing.T) {
	h := newNode(t, nil)
	before := treeOf(t, h.state)
	if err := signInOn(h, cliworker.Claude, 1).Run(); !errors.Is(err, cliworker.ErrConnectFirst) {
		t.Fatalf("err = %v", err)
	}
	if after := treeOf(t, h.state); !slices.Equal(before, after) {
		t.Fatalf("it made %q of %q", after, before)
	}
	h.w.NodeHomeForTest(1)
	h.w.NodeHomeForTest(2)
	if err := signInOn(h, cliworker.Claude, 1).Run(); !errors.Is(err, cliworker.ErrManyAccounts) {
		t.Fatalf("two accounts and no pairing: %v", err)
	}
}

func TestSigningInOnTheComputerUsesTheAccountItIsPairedWith(t *testing.T) {
	h := newNode(t, nil)
	h.w.NodeHomeForTest(2)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	paired := `{"user":1,"identity":"` + nacct(1).Identity + `"}`
	if err := os.WriteFile(filepath.Join(h.state, "identity"), []byte(paired), 0o600); err != nil {
		t.Fatal(err)
	}
	s := signInOn(h, cliworker.Claude, 1)
	s.Stdin = typed(t, clitest.GoodCode+"\n")
	if err := s.Run(); err != nil {
		t.Fatal(err)
	}
	if got := authCalls(t, dir); len(got) != 1 {
		t.Fatalf("CLI runs in the paired account's folder = %q", got)
	}
}
