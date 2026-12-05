//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestNodeLogoutLeavesNoSignInResult(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	ctx, a := t.Context(), nacct(1)
	h.prep(t, cliworker.Claude, "2", clitest.Scenario{})
	start := n.startLogin(t, cliworker.Claude, "2")
	attempt := cliworker.AttemptOf(start.StartedAt)
	if err := n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "2", attempt, clitest.GoodCode); err != nil {
		t.Fatal(err)
	}
	n.loginState(t, cliworker.Claude, "2", attempt, cliworker.LoginConnected)
	if err := n.client.NodeLogout(ctx, a, cliworker.Claude, "2"); err != nil {
		t.Fatal(err)
	}
	if status, err := n.client.NodeStatus(ctx, a, cliworker.Claude, "2"); err != nil || status.LoggedIn {
		t.Fatalf("status after logout: %+v, %v", status, err)
	}
	for _, pin := range []int64{0, attempt} {
		info, err := n.client.NodeLogin(ctx, a, cliworker.Claude, "2", pin)
		if !errors.Is(err, cliworker.ErrNoLogin) {
			t.Errorf("poll after logout with pin %d: state=%s, has URL=%v, error=%v", pin, info.State, info.URL != "", err)
		}
	}
}

func TestNodeStatusLeavesAnUnusedSlotUntouched(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	unused := filepath.Join(filepath.Dir(dir), "claude-2")
	if _, err := os.Stat(unused); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("slot already exists: %v", err)
	}
	st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, "2")
	if err != nil || st.LoggedIn {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if _, err := os.Stat(unused); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("status created the unused slot: %v", err)
	}
}

func TestNodeUnshowableChallengeCanBeRetried(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude-fixture")
	program := "#!/bin/sh\nprintf '%s\\n' 'https://claude.ai/" + strings.Repeat("a", 2100) + "'\nread code\n"
	if err := os.WriteFile(bin, []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { cfg.Bins[cliworker.Claude] = bin })
	n := newNodeAPI(t, h)
	first := n.startLogin(t, cliworker.Claude, "")
	if first.State != cliworker.LoginFailed || first.Message != "" || first.URL != "" || first.Code != "" {
		t.Fatalf("first = %+v", first)
	}
	l, ok := h.w.Login(nacct(1), cliworker.Claude, "")
	if !ok {
		t.Fatal("the sign-in is missing")
	}
	<-l.Done()
	again := n.startLogin(t, cliworker.Claude, "")
	if again.StartedAt.Equal(first.StartedAt) {
		t.Errorf("retry returned the same %s attempt", again.State)
	}
}

type observedContext struct {
	context.Context
	observed chan struct{}
	once     sync.Once
}

func (ctx *observedContext) Err() error {
	err := ctx.Context.Err()
	ctx.once.Do(func() { close(ctx.observed) })
	return err
}

func TestNodeCancelledStartCannotLaunchAfterTheNodeLockWait(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	entered, release := make(chan struct{}), make(chan struct{})
	restore := cliworker.SetStartPauseForTest(func() {
		close(entered)
		<-release
	})
	defer restore()
	turnCtx, cancelTurn := context.WithCancel(t.Context())
	defer cancelTurn()
	turnDone := make(chan error, 1)
	go func() {
		_, err := h.w.StartNodeContext(turnCtx, nspec("held", 1, cliworker.Codex, "go"))
		turnDone <- err
	}()
	<-entered
	requestCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observed := &observedContext{Context: requestCtx, observed: make(chan struct{})}
	req := httptest.NewRequest("POST", "/logins", strings.NewReader(`{"user":1,"cli":"claude","slot":""}`)).WithContext(observed)
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	rec := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		n.handler.ServeHTTP(rec, req)
	}()
	<-observed.observed
	cancel()
	cancelTurn()
	close(release)
	if err := <-turnDone; err != nil {
		t.Logf("the held turn: %v", err)
	}
	<-finished
	if _, ok := h.w.Login(nacct(1), cliworker.Claude, ""); ok {
		t.Errorf("the cancelled request launched a sign-in while waiting for the node lock")
	}
	if rec.Body.Len() != 0 {
		t.Errorf("the cancelled request got a response body")
	}
}

func TestNodeLoginSlotStaysHeldWhileItsGroupRemains(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	a := nacct(1)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	l, ok := h.w.Login(a, cliworker.Claude, "")
	if !ok {
		t.Fatal("the first login is missing")
	}
	firstPID := clitest.AuthCalls(t, dir)[0].PID
	defer cliworker.SetRecordWaitForTest(25 * time.Millisecond)()
	var mu sync.Mutex
	present := true
	defer cliworker.SetGroupExistsForTest(func(pid int) bool {
		mu.Lock()
		defer mu.Unlock()
		return pid == firstPID && present
	})()
	if err := n.client.NodeCancelLogin(t.Context(), a, cliworker.Claude, "", cliworker.AttemptOf(first.StartedAt)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
		t.Fatal("the sign-in ended while its process group was still present")
	case <-time.After(300 * time.Millisecond):
	}
	again := n.startLogin(t, cliworker.Claude, "")
	if !again.StartedAt.Equal(first.StartedAt) || len(authCalls(t, dir)) != 1 {
		t.Errorf("started a second helper while the first group is still present: same attempt=%v, calls=%v", again.StartedAt.Equal(first.StartedAt), authCalls(t, dir))
	}
	mu.Lock()
	present = false
	mu.Unlock()
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-in did not end once its group was gone")
	}
}

func TestNodeAttemptsStayPositiveAtTheEpoch(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	defer cliworker.SetLoginClockForTest(func() time.Time { return time.Unix(0, 0) })()
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	if got := cliworker.AttemptOf(first.StartedAt); got <= 0 {
		t.Errorf("first attempt at Unix epoch = %d", got)
	}
}

func TestNodeBlockedPipeWriteHoldsNothingBack(t *testing.T) {
	h := newNode(t, nil)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	a := nacct(1)
	l, err := h.w.StartLogin(a, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	attempt := l.AttemptForTest()
	entered, release := l.BlockInputForTest()
	defer release()
	queued := make(chan error, 1)
	go func() {
		queued <- h.w.NodeSubmitLoginCode(a, cliworker.Claude, "", attempt, clitest.GoodCode)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the code never reached the pipe")
	}
	within(t, "a poll", func() { _, _ = h.w.NodeLogin(a, cliworker.Claude, "", attempt) })
	within(t, "Info", func() { _ = l.Info() })
	within(t, "a cancel", func() {
		if err := h.w.NodeCancelLogin(a, cliworker.Claude, "", attempt); err != nil {
			t.Error(err)
		}
	})
	within(t, "StopAll", h.w.StopAll)
	release()
	if err := <-queued; err != nil && !errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("the queued code: %v", err)
	}
}

func TestNodeCodexStatusRunsWithItsRecord(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Codex, "", clitest.Scenario{RecordsDir: h.w.StateDirForTest()})
	if _, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Codex, ""); err != nil {
		t.Fatal(err)
	}
	calls := clitest.AuthCalls(t, dir)
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	names := recordNames(calls[0])
	if len(names) != 1 || !strings.HasPrefix(names[0], "login-codex-0-") {
		t.Fatalf("the Codex status run saw the records %v", calls[0].Records)
	}
}
