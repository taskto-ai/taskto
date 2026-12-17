package nodes

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/privcheck"
)

const syntheticSignInCode = "good-code"

func syntheticAuth() int {
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	if config == "" || os.Getenv("TASKTO_TOOLS_TOKEN") != "" || os.Getenv("TASKTO_TEST_ORDINARY") != "" || privcheck.Ordinary(windows.GetCurrentProcessToken()) != nil {
		return 1
	}
	credentials := filepath.Join(config, ".credentials.json")
	switch strings.Join(os.Args[1:], " ") {
	case "auth login --claudeai":
		fmt.Fprintln(os.Stderr, "If the browser didn't open, visit: https://claude.com/cai/oauth/authorize?code=true&state=fake")
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || strings.TrimSpace(code) != syntheticSignInCode {
			return 2
		}
		if os.WriteFile(credentials, []byte("token"), 0o600) != nil {
			return 3
		}
		return 0
	case "auth status --json":
		if _, err := os.Stat(credentials); err != nil {
			fmt.Println(`{"loggedIn":false}`)
			return 1
		}
		fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
		return 0
	case "auth logout":
		if os.Remove(credentials) != nil {
			return 5
		}
		return 0
	}
	return 4
}

func signInFinal(t *testing.T, client *cliworker.Remote, attempt int64) cliworker.LoginInfo {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var info cliworker.LoginInfo
	awaitGate(t, "the sign-in to end", func() bool {
		var err error
		info, err = client.NodeLogin(ctx, testAccount, cliworker.Claude, "", attempt)
		return err == nil && info.State.Final()
	})
	return info
}

func credentialFiles(t *testing.T, s *windowsSession, slot string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(s.dir), "work", "*", "cli", "claude"+slot, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestWindowsGateSignInRunsAsThePersonInThePrivateFolder(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := syntheticSession(t)
	h := sessionHarness(t, s)
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	a := testAccount
	if st, err := client.NodeStatus(ctx, a, cliworker.Claude, ""); err != nil || st.LoggedIn {
		t.Fatal("signed in before any sign-in", st, err)
	}
	info, err := client.NodeStartLogin(ctx, a, cliworker.Claude, "")
	if err != nil || info.State != cliworker.LoginWaiting || !info.URLTrusted || !info.NeedsCode {
		t.Fatal("start", info, err)
	}
	attempt := cliworker.AttemptOf(info.StartedAt)
	if err := client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attempt, "wrong-code"); err != nil {
		t.Fatal(err)
	}
	if info := signInFinal(t, client, attempt); info.State != cliworker.LoginFailed {
		t.Fatal("a wrong code signed in", info)
	}
	if st, err := client.NodeStatus(ctx, a, cliworker.Claude, ""); err != nil || st.LoggedIn {
		t.Fatal("signed in after a wrong code", st, err)
	}
	info, err = client.NodeStartLogin(ctx, a, cliworker.Claude, "")
	if err != nil || info.State != cliworker.LoginWaiting {
		t.Fatal("second start", info, err)
	}
	attempt = cliworker.AttemptOf(info.StartedAt)
	if err := client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attempt, syntheticSignInCode); err != nil {
		t.Fatal(err)
	}
	if info := signInFinal(t, client, attempt); info.State != cliworker.LoginConnected {
		t.Fatal("the right code did not sign in", info)
	}
	if st, err := client.NodeStatus(ctx, a, cliworker.Claude, ""); err != nil || !st.LoggedIn || st.Method != "claude.ai" {
		t.Fatal("status after sign-in", st, err)
	}
	if got := credentialFiles(t, s, ""); len(got) != 1 {
		t.Fatal("the CLI's files are not in the private state directory", got)
	}
	if st, err := client.NodeStatus(ctx, a, cliworker.Claude, "2"); err != nil || st.LoggedIn {
		t.Fatal("another account is signed in", st, err)
	}
	if got := credentialFiles(t, s, "2"); len(got) != 0 {
		t.Fatal("status made another account's folder", got)
	}
	awaitGate(t, "the finished sign-in in the log", func() bool { return logContains(s, "login-finished") })
	log := windowsLog(t, s, "session.log")
	if strings.Count(log, " login-start\n") != 2 || strings.Count(log, " login-failed\n") != 1 || strings.Count(log, " login-finished\n") != 1 {
		t.Fatal(log)
	}
	for _, value := range []string{syntheticSignInCode, "wrong-code", "synthetic.exe", a.Identity} {
		if strings.Contains(log, value) {
			t.Fatal("log contains input", value)
		}
	}
	if err := client.NodeLogout(ctx, a, cliworker.Claude, ""); err != nil {
		t.Fatal(err)
	}
	if st, err := client.NodeStatus(ctx, a, cliworker.Claude, ""); err != nil || st.LoggedIn {
		t.Fatal("signed in after logout", st, err)
	}
	if got := credentialFiles(t, s, ""); len(got) != 0 {
		t.Fatal("logout kept the CLI's files", got)
	}
}

func TestWindowsGateSignInCancelAndForeignAccounts(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := syntheticSession(t)
	h := sessionHarness(t, s)
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	a := testAccount
	foreign := a
	foreign.User++
	if _, err := client.NodeStartLogin(ctx, foreign, cliworker.Claude, ""); err == nil {
		t.Fatal("a foreign user signed in")
	}
	foreign = a
	foreign.Identity = strings.Repeat("1", 32)
	if _, err := client.NodeStartLogin(ctx, foreign, cliworker.Claude, ""); err == nil {
		t.Fatal("a foreign pin signed in")
	}
	if _, err := client.NodeStartLogin(ctx, a, cliworker.Codex, ""); err == nil {
		t.Fatal("a CLI the computer does not run")
	}
	info, err := client.NodeStartLogin(ctx, a, cliworker.Claude, "")
	if err != nil || info.State != cliworker.LoginWaiting {
		t.Fatal("start", info, err)
	}
	attempt := cliworker.AttemptOf(info.StartedAt)
	if err := client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attempt+1); err == nil {
		t.Fatal("cancelled another attempt")
	}
	if err := client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attempt); err != nil {
		t.Fatal(err)
	}
	if info := signInFinal(t, client, attempt); info.State != cliworker.LoginCancelled {
		t.Fatal("not cancelled", info)
	}
	awaitGate(t, "the stopped sign-in in the log", func() bool { return logContains(s, "login-stopped") })
	if got := credentialFiles(t, s, ""); len(got) != 0 {
		t.Fatal("a cancelled sign-in left credentials", got)
	}
}
