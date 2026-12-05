//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestNodeStatusLeavesExistingSettingsUntouched(t *testing.T) {
	for _, tc := range []struct {
		cli    cliworker.CLI
		config string
	}{
		{cliworker.Claude, "settings.json"},
		{cliworker.Codex, "config.toml"},
	} {
		t.Run(string(tc.cli), func(t *testing.T) {
			h := newNode(t, nil)
			n := newNodeAPI(t, h)
			dir := h.prep(t, tc.cli, "", clitest.Scenario{})
			settings := filepath.Join(dir, tc.config)
			const prior = "settings sentinel\n"
			if err := os.WriteFile(settings, []byte(prior), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := n.client.NodeStatus(t.Context(), nacct(1), tc.cli, ""); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(settings)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != prior {
				t.Errorf("a status replaced the existing %s", tc.config)
			}
		})
	}
}

func unshowableFixture(t *testing.T, ignoreTerm bool) (*nodeHarness, *nodeAPI) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude-fixture")
	program := "#!/bin/sh\n"
	if ignoreTerm {
		program += "trap '' TERM\n"
	}
	program += "printf '%s\\n' 'https://claude.ai/" + strings.Repeat("a", 2100) + "'\nread code\n"
	if err := os.WriteFile(bin, []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) {
		cfg.Bins[cliworker.Claude] = bin
		cfg.StopGrace = time.Second
	})
	return h, newNodeAPI(t, h)
}

func TestNodeUnshowableChallengeIsStoppedWithoutAnyPoll(t *testing.T) {
	h, _ := unshowableFixture(t, false)
	l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the helper went on waiting for input with a challenge nobody can show")
	}
	if info := l.Info(); info.State != cliworker.LoginFailed || info.URL != "" || info.Message != "" {
		t.Fatalf("info = %+v", info)
	}
}

func TestNodePollingChangesNothingOfALogin(t *testing.T) {
	h, n := unshowableFixture(t, true)
	l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	before := l.Info()
	for range 3 {
		if _, err := n.client.NodeLogin(t.Context(), nacct(1), cliworker.Claude, "", l.AttemptForTest()); err != nil {
			t.Fatal(err)
		}
	}
	if after := l.Info(); after != before {
		t.Fatalf("polls changed the sign-in:\n%+v\n%+v", before, after)
	}
}

func TestNodeImmediateRetryOfAnUnshowableChallengeIsANewAttempt(t *testing.T) {
	_, n := unshowableFixture(t, true)
	first := n.startLogin(t, cliworker.Claude, "")
	if first.State != cliworker.LoginFailed {
		t.Fatalf("first state = %s", first.State)
	}
	retry := n.startLogin(t, cliworker.Claude, "")
	if retry.StartedAt.Equal(first.StartedAt) {
		t.Errorf("the retry returned the same %s attempt while the old helper was stopping", retry.State)
	}
}

func TestNodeCancelledStartAnswersNothingForAnExistingAttempt(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	entered, release := make(chan struct{}), make(chan struct{})
	defer cliworker.SetStartPauseForTest(func() { close(entered); <-release })()
	turnCtx, cancelTurn := context.WithCancel(t.Context())
	defer cancelTurn()
	turnDone := make(chan struct{})
	go func() {
		defer close(turnDone)
		_, _ = h.w.StartNodeContext(turnCtx, nspec("held", 1, cliworker.Codex, "go"))
	}()
	<-entered
	requestCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &observedContext{Context: requestCtx, observed: make(chan struct{})}
	req := httptest.NewRequest("POST", "/logins", strings.NewReader(`{"user":1,"cli":"claude","slot":""}`)).WithContext(ctx)
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	response := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() { defer close(finished); n.handler.ServeHTTP(response, req) }()
	<-ctx.observed
	cancel()
	cancelTurn()
	close(release)
	<-turnDone
	<-finished
	if response.Body.Len() != 0 {
		t.Errorf("a cancelled start answered with the existing attempt")
	}
	if l, ok := h.w.Login(nacct(1), cliworker.Claude, ""); !ok || !l.Info().StartedAt.Equal(first.StartedAt) {
		t.Fatal("the existing attempt changed")
	}
}

func TestNodeAttemptsRefuseAClockPastTheWireRange(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	defer cliworker.SetLoginClockForTest(func() time.Time { return time.Unix(0, math.MaxInt64) })()
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	h.prep(t, cliworker.Claude, "2", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	if got := cliworker.AttemptOf(first.StartedAt); got != math.MaxInt64 {
		t.Fatalf("first attempt = %d", got)
	}
	if info, err := n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Claude, "2"); err == nil {
		t.Fatalf("an attempt past the wire's range was given: %+v", info)
	}
}

func TestNodeLoginKeepsItsSlotWhileItsRecordCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process ignores folder modes")
	}
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	a := nacct(1)
	l, ok := h.w.Login(a, cliworker.Claude, "")
	if !ok {
		t.Fatal("the login is missing")
	}
	state := h.w.StateDirForTest()
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(state, 0o700) }()
	if err := n.client.NodeCancelLogin(t.Context(), a, cliworker.Claude, "", cliworker.AttemptOf(first.StartedAt)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
		t.Fatal("the login released its slot with its record still on disk")
	case <-time.After(700 * time.Millisecond):
	}
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the login did not end once its record could be removed")
	}
	files, err := filepath.Glob(filepath.Join(state, "login-*.pid"))
	if err != nil || len(files) != 0 {
		t.Fatalf("records %v, %v", files, err)
	}
	if _, err := os.Stat(state); errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the state folder is gone")
	}
}

func TestNodeLaterOutputNeverRestoresAFailedChallenge(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex-fixture")
	program := "#!/bin/sh\ntrap '' TERM\nprintf '%s\\n' 'Visit https://auth.openai.com/" + strings.Repeat("a", 2100) + "' 'Enter this one-time code:' 'ABCD-12345'\nsleep 0.4\nprintf '%s\\n' 'still waiting'\nsleep 30\n"
	if err := os.WriteFile(bin, []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) {
		cfg.Bins[cliworker.Codex] = bin
		cfg.StopGrace = 3 * time.Second
	})
	l, err := h.w.StartLogin(nacct(1), cliworker.Codex, "")
	if err != nil {
		t.Fatal(err)
	}
	if info := l.Info(); info.State != cliworker.LoginFailed || info.URL != "" || info.Code != "" {
		t.Fatalf("info = %+v", info)
	}
	time.Sleep(900 * time.Millisecond)
	if info := l.Info(); info.State != cliworker.LoginFailed || info.URL != "" || info.Code != "" {
		t.Fatalf("later output restored the challenge: %+v", info)
	}
}

func TestNodeLoginKeepsItsSlotWhileItsStatusRecordRemains(t *testing.T) {
	h := newNode(t, nil)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	a := nacct(1)
	l, err := h.w.StartLogin(a, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	loginPID := clitest.AuthCalls(t, dir)[0].PID
	defer cliworker.SetRecordWaitForTest(25 * time.Millisecond)()
	var present atomic.Bool
	present.Store(true)
	defer cliworker.SetGroupExistsForTest(func(pid int) bool { return pid != loginPID && present.Load() })()
	if err := h.w.NodeSubmitLoginCode(a, cliworker.Claude, "", l.AttemptForTest(), clitest.GoodCode); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the post-login status run to start", func() bool { return len(clitest.AuthCalls(t, dir)) == 2 })
	select {
	case <-l.Done():
		t.Fatal("the login released its slot while its status run's group was still there")
	case <-time.After(700 * time.Millisecond):
	}
	present.Store(false)
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the login did not end once the status run's group was gone")
	}
	if info := l.Info(); info.State != cliworker.LoginConnected {
		t.Fatalf("info = %+v", info)
	}
	files, err := filepath.Glob(filepath.Join(h.w.StateDirForTest(), "login-*.pid"))
	if err != nil || len(files) != 0 {
		t.Fatalf("records %v, %v", files, err)
	}
}

func TestNodeStatusOfAnExistingSlotProvisionsNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	tmp := h.w.LayoutForTest().Home(h.w.NodeHomeForTest(1)).Tmp
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if _, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a status recreated the missing tmp folder: %v", err)
	}
}

func TestNodeStatusOfAnUnusedSlotRunsNoCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude-fixture")
	script := "#!/bin/sh\nprintf '%s\\n' ran > \"$HOME/probe-ran\"\nprintf '%s\\n' '{\"loggedIn\":false}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { cfg.Bins[cliworker.Claude] = bin })
	n := newNodeAPI(t, h)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, "2")
	if err != nil || st.LoggedIn {
		t.Fatalf("status = %+v, %v", st, err)
	}
	home := h.w.LayoutForTest().Home(h.w.NodeHomeForTest(1)).Home
	if _, err := os.Stat(filepath.Join(home, "probe-ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the status CLI ran for an unused slot: %v", err)
	}
}

func cancelledWhileRecordCannotBeRemoved(t *testing.T, method, path, body string, scenario clitest.Scenario, started string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a root process ignores folder modes")
	}
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", scenario)
	state := h.w.StateDirForTest()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	response := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		n.handler.ServeHTTP(response, req)
	}()
	defer func() {
		cancel()
		_ = os.Chmod(state, 0o700)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("the handler was still running after the record could be removed")
		}
	}()
	eventually(t, "the CLI to start", func() bool {
		_, err := os.Stat(filepath.Join(dir, started))
		return err == nil
	})
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-finished:
		if response.Body.Len() != 0 {
			t.Errorf("a cancelled request wrote a response")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a cancelled request still holds its handler while the record cannot be removed")
	}
}

func TestNodeCancelledStatusReturnsWhileItsRecordCannotBeRemoved(t *testing.T) {
	cancelledWhileRecordCannotBeRemoved(t, http.MethodGet, "/status/1/claude", "", clitest.Scenario{StatusSleepMS: 30000}, clitest.StatusStarted)
}

func TestNodeCancelledLogoutReturnsWhileItsRecordCannotBeRemoved(t *testing.T) {
	cancelledWhileRecordCannotBeRemoved(t, http.MethodPost, "/logout", `{"user":1,"cli":"claude","slot":""}`, clitest.Scenario{LogoutSleepMS: 30000}, clitest.LogoutStarted)
}
