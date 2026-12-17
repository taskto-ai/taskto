//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (h *nodeHarness) prep(t *testing.T, cli cliworker.CLI, slot cliworker.Slot, s clitest.Scenario) string {
	t.Helper()
	dirs, err := h.w.LayoutForTest().Ensure(h.w.NodeHomeForTest(1))
	if err != nil {
		t.Fatal(err)
	}
	dir := dirs.ConfigOf(cli, slot)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, dir, s)
	return dir
}

func (n *nodeAPI) startLogin(t *testing.T, cli cliworker.CLI, slot cliworker.Slot) cliworker.LoginInfo {
	t.Helper()
	info, err := n.client.NodeStartLogin(t.Context(), nacct(1), cli, slot)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func (n *nodeAPI) loginState(t *testing.T, cli cliworker.CLI, slot cliworker.Slot, attempt int64, want cliworker.LoginState) cliworker.LoginInfo {
	t.Helper()
	var info cliworker.LoginInfo
	eventually(t, "the login to be "+string(want), func() bool {
		var err error
		if info, err = n.client.NodeLogin(t.Context(), nacct(1), cli, slot, attempt); err != nil {
			t.Fatal(err)
		}
		return info.State == want
	})
	return info
}

func authCalls(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, c := range clitest.AuthCalls(t, dir) {
		out = append(out, c.Args[0]+" "+c.Args[1])
	}
	return out
}

func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s was held up", what)
	}
}

func TestNodeLoginRoundTripOnEachCLI(t *testing.T) {
	for _, tc := range []struct {
		cli  cliworker.CLI
		slot cliworker.Slot
	}{{cliworker.Claude, ""}, {cliworker.Claude, "2"}, {cliworker.Codex, ""}, {cliworker.Grok, "3"}} {
		t.Run(string(tc.cli)+string(tc.slot), func(t *testing.T) {
			h := newNode(t, nil)
			n := newNodeAPI(t, h)
			ctx, a := t.Context(), nacct(1)
			dir := h.prep(t, tc.cli, tc.slot, clitest.Scenario{})
			info := n.startLogin(t, tc.cli, tc.slot)
			attempt := cliworker.AttemptOf(info.StartedAt)
			if info.State != cliworker.LoginWaiting || info.NeedsCode != (tc.cli == cliworker.Claude) || attempt <= 0 {
				t.Fatalf("info = %+v", info)
			}
			if tc.cli == cliworker.Claude {
				if err := n.client.NodeSubmitLoginCode(ctx, a, tc.cli, tc.slot, attempt, "two words"); !errors.Is(err, cliworker.ErrBadCode) {
					t.Fatalf("a bad code: %v", err)
				}
				if err := n.client.NodeSubmitLoginCode(ctx, a, tc.cli, tc.slot, attempt, clitest.GoodCode); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := n.client.NodeSubmitLoginCode(ctx, a, tc.cli, tc.slot, attempt, "x"); !errors.Is(err, cliworker.ErrNoCodeNeeded) {
					t.Fatalf("a code for a device login: %v", err)
				}
				clitest.Approve(t, dir)
			}
			n.loginState(t, tc.cli, tc.slot, attempt, cliworker.LoginConnected)
			st, err := n.client.NodeStatus(ctx, a, tc.cli, tc.slot)
			if err != nil || !st.LoggedIn || st.Method == "" {
				t.Fatalf("status = %+v, %v", st, err)
			}
			if err := n.client.NodeCancelLogin(ctx, a, tc.cli, tc.slot, attempt); err != nil {
				t.Fatalf("cancel of a finished attempt: %v", err)
			}
			if got, err := n.client.NodeLogin(ctx, a, tc.cli, tc.slot, 0); err != nil || got.State != cliworker.LoginConnected {
				t.Fatalf("the finished result with no attempt: %+v, %v", got, err)
			}
			if _, err := n.client.NodeLogin(ctx, a, tc.cli, tc.slot, attempt+1); !errors.Is(err, cliworker.ErrNoLogin) {
				t.Fatalf("another attempt: %v", err)
			}
			if err := n.client.NodeLogout(ctx, a, tc.cli, tc.slot); err != nil {
				t.Fatal(err)
			}
			if st, err := n.client.NodeStatus(ctx, a, tc.cli, tc.slot); err != nil || st.LoggedIn {
				t.Fatalf("status after logout = %+v, %v", st, err)
			}
		})
	}
}

func TestNodeFinishedResultsAreReadable(t *testing.T) {
	for name, tc := range map[string]struct {
		code string
		want cliworker.LoginState
		stop bool
	}{
		"failed":    {code: "wrong-code", want: cliworker.LoginFailed},
		"cancelled": {stop: true, want: cliworker.LoginCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			h := newNode(t, nil)
			n := newNodeAPI(t, h)
			ctx, a := t.Context(), nacct(1)
			h.prep(t, cliworker.Claude, "", clitest.Scenario{})
			attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)
			if tc.stop {
				if err := n.client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attempt); err != nil {
					t.Fatal(err)
				}
			} else if err := n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attempt, tc.code); err != nil {
				t.Fatal(err)
			}
			n.loginState(t, cliworker.Claude, "", attempt, tc.want)
			if got, err := n.client.NodeLogin(ctx, a, cliworker.Claude, "", 0); err != nil || got.State != tc.want {
				t.Fatalf("with no attempt: %+v, %v", got, err)
			}
		})
	}
}

func TestNodeDelayedRequestsNeverReachANewerLogin(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	ctx, a := t.Context(), nacct(1)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	first := n.startLogin(t, cliworker.Claude, "")
	attemptA := cliworker.AttemptOf(first.StartedAt)
	if err := n.client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attemptA); err != nil {
		t.Fatal(err)
	}
	var second cliworker.LoginInfo
	eventually(t, "a new login after the first was reaped", func() bool {
		second = n.startLogin(t, cliworker.Claude, "")
		return !second.StartedAt.Equal(first.StartedAt)
	})
	attemptB := cliworker.AttemptOf(second.StartedAt)
	if attemptB <= attemptA || second.State != cliworker.LoginWaiting {
		t.Fatalf("second = %+v (first %d)", second, attemptA)
	}
	if _, err := n.client.NodeLogin(ctx, a, cliworker.Claude, "", attemptA); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Errorf("a poll for the old attempt: %v", err)
	}
	if err := n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attemptA, "wrong-code"); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Errorf("a code for the old attempt: %v", err)
	}
	if err := n.client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attemptA); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Errorf("a cancel for the old attempt: %v", err)
	}
	if got := n.loginState(t, cliworker.Claude, "", attemptB, cliworker.LoginWaiting); got.State != cliworker.LoginWaiting {
		t.Fatalf("the newer login was touched: %+v", got)
	}
	if err := n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attemptB, clitest.GoodCode); err != nil {
		t.Fatal(err)
	}
	n.loginState(t, cliworker.Claude, "", attemptB, cliworker.LoginConnected)
}

func TestNodeCancelledLoginKeepsItsSlotUntilItIsReaped(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{HoldSignals: true})
	first := n.startLogin(t, cliworker.Claude, "")
	if err := n.client.NodeCancelLogin(t.Context(), nacct(1), cliworker.Claude, "", cliworker.AttemptOf(first.StartedAt)); err != nil {
		t.Fatal(err)
	}
	oldGroup := clitest.AuthCalls(t, dir)[0].PID
	next := n.startLogin(t, cliworker.Claude, "")
	if next.StartedAt.Equal(first.StartedAt) || next.State != cliworker.LoginWaiting {
		t.Fatalf("a start after a cancel gave %+v", next)
	}
	if err := syscall.Kill(-oldGroup, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("a second helper was launched while the old CLI's group was still there: %v", err)
	}
	if calls := authCalls(t, dir); len(calls) != 2 {
		t.Fatalf("calls %v", calls)
	}
}

func TestNodeConcurrentStartsLaunchOneHelper(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	var wg sync.WaitGroup
	got := make([]cliworker.LoginInfo, 8)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Claude, "")
		}()
	}
	wg.Wait()
	for _, info := range got {
		if info.StartedAt.IsZero() || !info.StartedAt.Equal(got[0].StartedAt) {
			t.Fatalf("starts gave different attempts: %+v", got)
		}
	}
	if calls := authCalls(t, dir); len(calls) != 1 {
		t.Fatalf("helpers launched: %v", calls)
	}
}

func recordNames(c clitest.Call) []string {
	var names []string
	for _, r := range c.Records {
		names = append(names, strings.Fields(r)[0])
	}
	return names
}

func TestNodeLoginProcessesAreRecordedBeforeTheyRunAndRemovedAfter(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{RecordsDir: h.w.StateDirForTest()})
	info := n.startLogin(t, cliworker.Claude, "")
	calls := clitest.AuthCalls(t, dir)
	if len(calls) != 1 || len(calls[0].Records) != 1 {
		t.Fatalf("the CLI's first step saw %+v", calls)
	}
	fields := strings.Fields(calls[0].Records[0])
	if len(fields) < 4 || fields[2] != strconv.Itoa(calls[0].PID) || !strings.HasPrefix(fields[0], "login-claude-0-") {
		t.Fatalf("record %q for pid %d", calls[0].Records[0], calls[0].PID)
	}
	if _, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, ""); err != nil {
		t.Fatal(err)
	}
	calls = clitest.AuthCalls(t, dir)
	statusNames := recordNames(calls[len(calls)-1])
	if len(calls) != 2 || calls[1].Args[1] != "status" || len(statusNames) != 2 || statusNames[0] == statusNames[1] {
		t.Fatalf("the status run's records: %+v", calls)
	}
	if err := n.client.NodeCancelLogin(t.Context(), nacct(1), cliworker.Claude, "", cliworker.AttemptOf(info.StartedAt)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the records to be removed", func() bool { return len(recordsOf(t, h)) == 0 })
}

func TestNodeLoginThatCannotPublishItsRecordRunsNoCLI(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a root process ignores folder modes")
	}
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	state := h.w.StateDirForTest()
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(state, 0o700) }()
	info := n.startLogin(t, cliworker.Claude, "")
	if info.State != cliworker.LoginFailed || strings.Contains(info.Message, state) || strings.Contains(info.Message, h.state) {
		t.Fatalf("info = %+v", info)
	}
	if calls := authCalls(t, dir); len(calls) != 0 {
		t.Fatalf("the CLI ran without a record: %v", calls)
	}
}

func TestNodeLoginHelperFailureTextIsFixed(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "claude-is-gone")
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { cfg.Bins[cliworker.Claude] = gone })
	n := newNodeAPI(t, h)
	info := n.startLogin(t, cliworker.Claude, "")
	if info.State != cliworker.LoginFailed || info.Message == "" || strings.Contains(info.Message, gone) || strings.Contains(info.Message, "helper") || strings.Contains(info.Message, os.TempDir()) {
		t.Fatalf("info = %+v", info)
	}
}

func treeOf(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestNodeStatusOfAnUnknownAccountIsSignedOutAndCreatesNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	before := treeOf(t, h.state)
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
		st, err := n.client.NodeStatus(t.Context(), nacct(1), cli, "")
		if err != nil || st.LoggedIn {
			t.Fatalf("%s status = %+v, %v", cli, st, err)
		}
	}
	if after := treeOf(t, h.state); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("a status of an unknown account changed the node's files:\n%v\n%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Fatal("a status paired the node")
	}
}

func TestNodeStatusOfAnUnavailableCLIIsRefusedAndAFailedProbeIsNotSignedOut(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { delete(cfg.Bins, cliworker.Grok) })
	n := newNodeAPI(t, h)
	if _, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Grok, ""); !errors.Is(err, cliworker.ErrNotOnComputer) {
		t.Fatalf("a CLI the computer lacks: %v", err)
	}
	if _, err := n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Grok, ""); !errors.Is(err, cliworker.ErrNotOnComputer) {
		t.Fatalf("a login for a CLI the computer lacks: %v", err)
	}
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	clitest.SignIn(t, "claude", dir)
	if err := os.Chmod(filepath.Dir(dir), 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Dir(dir), 0o700) }()
	if os.Geteuid() != 0 {
		if st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, ""); err == nil && !st.LoggedIn {
			t.Fatalf("a probe that could not run was read as signed out: %+v", st)
		}
	}
}

func TestNodeLoginOnAnUnboundNodeBindsNothingAndIgnoresTheContainersHeaders(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	req := httptest.NewRequest(http.MethodPost, "/logins", strings.NewReader(`{"user":1,"cli":"claude","slot":""}`))
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	req.Header.Set("X-Taskto-Installation", "some-other-installation")
	req.Header.Set("X-Taskto-Boot", "some-boot")
	rec := httptest.NewRecorder()
	n.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"identity", "paired"} {
		if _, err := os.Stat(filepath.Join(h.state, name)); err == nil {
			t.Errorf("a login bound the node (%s)", name)
		}
	}
	if got := h.w.InstallationForTest(); got != "" {
		t.Fatalf("the node's volume took the request's installation %q", got)
	}
}

func TestNodeBoundToAnotherAccountRefusesItsLogins(t *testing.T) {
	h := newNode(t, nil)
	if _, err := h.w.StartNode(nspec("t", 1, cliworker.Codex, "go")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.w.NodeStartLogin(t.Context(), nacct(2), cliworker.Claude, ""); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("a login of another account: %v", err)
	}
}

func TestNodeLoginRoutesRefuseAnyoneButThePairedAccount(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	ctx := t.Context()
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)
	others := map[string]cliowner.Account{
		"another identity": {User: 1, Identity: cliworker.IdentityForTest(2)},
		"another number":   {User: 2, Identity: cliworker.IdentityForTest(1)},
		"another pair":     nacct(2),
	}
	for name, a := range others {
		calls := map[string]error{
			"start":  func() error { _, err := n.client.NodeStartLogin(ctx, a, cliworker.Claude, ""); return err }(),
			"poll":   func() error { _, err := n.client.NodeLogin(ctx, a, cliworker.Claude, "", attempt); return err }(),
			"code":   n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", attempt, "wrong-code"),
			"cancel": n.client.NodeCancelLogin(ctx, a, cliworker.Claude, "", attempt),
			"status": func() error { _, err := n.client.NodeStatus(ctx, a, cliworker.Claude, ""); return err }(),
			"logout": n.client.NodeLogout(ctx, a, cliworker.Claude, ""),
		}
		for call, err := range calls {
			if !errors.Is(err, cliworker.ErrUnknownAccount) {
				t.Errorf("%s: %s = %v", name, call, err)
			}
		}
	}
	n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginWaiting)
	routes := []struct{ method, path, query, body string }{
		{"POST", "/logins", "", `{"user":1,"cli":"claude","slot":""}`},
		{"GET", "/logins/1/claude", "", ""},
		{"DELETE", "/logins/1/claude", "attempt=" + strconv.FormatInt(attempt, 10), ""},
		{"POST", "/logins/1/claude/code", "attempt=" + strconv.FormatInt(attempt, 10), `{"code":"wrong-code"}`},
		{"GET", "/status/1/claude", "", ""},
		{"POST", "/logout", "", `{"user":1,"cli":"claude","slot":""}`},
	}
	for _, r := range routes {
		id := cliworker.IdentityForTest(1)
		for name, ids := range map[string][]string{"no identity": nil, "two identities": {id, id}} {
			rec := n.do(r.method, r.path, r.query, strings.NewReader(r.body), ids...)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid" {
				t.Errorf("%s %s with %s: %d %s", r.method, r.path, name, rec.Code, rec.Body.String())
			}
		}
	}
	n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginWaiting)
}

func TestNodeLoginBodiesAreStrict(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	id := cliworker.IdentityForTest(1)
	dirs := map[cliworker.Slot]string{"": h.prep(t, cliworker.Claude, "", clitest.Scenario{}), "2": h.prep(t, cliworker.Claude, "2", clitest.Scenario{})}
	for _, dir := range dirs {
		clitest.SignIn(t, "claude", dir)
	}
	bodies := map[string]string{
		"no slot":         `{"user":1,"cli":"claude"}`,
		"null slot":       `{"user":1,"cli":"claude","slot":null}`,
		"numeric slot":    `{"user":1,"cli":"claude","slot":2}`,
		"no cli":          `{"user":1,"slot":""}`,
		"no user":         `{"cli":"claude","slot":""}`,
		"user zero":       `{"user":0,"cli":"claude","slot":""}`,
		"string user":     `{"user":"1","cli":"claude","slot":""}`,
		"unknown field":   `{"user":1,"cli":"claude","slot":"","x":1}`,
		"duplicate key":   `{"user":1,"user":1,"cli":"claude","slot":""}`,
		"case variant":    `{"User":1,"cli":"claude","slot":""}`,
		"trailing data":   `{"user":1,"cli":"claude","slot":""} {}`,
		"opencode":        `{"user":1,"cli":"opencode","slot":""}`,
		"shared slot":     `{"user":1,"cli":"claude","slot":"s1"}`,
		"bad slot":        `{"user":1,"cli":"claude","slot":"x"}`,
		"not text":        "{\"user\":1,\"cli\":\"claude\",\"slot\":\"\xff\"}",
		"over the limit":  `{"user":1,"cli":"claude","slot":"` + strings.Repeat("x", 17<<10) + `"}`,
		"not json":        `nope`,
		"an array":        `[]`,
		"another user":    `{"user":2,"cli":"claude","slot":""}`,
		"empty":           ``,
		"null":            `null`,
		"the wrong shape": `{"user":1,"cli":["claude"],"slot":""}`,
	}
	for _, path := range []string{"/logins", "/logout"} {
		for name, body := range bodies {
			rec := n.do("POST", path, "", strings.NewReader(body), id)
			wantStatus := http.StatusBadRequest
			if name == "another user" {
				wantStatus = http.StatusConflict
			}
			if rec.Code != wantStatus {
				t.Errorf("%s with %s: %d %s", path, name, rec.Code, rec.Body.String())
			}
		}
		if rec := n.do("POST", path, "x=1", strings.NewReader(`{"user":1,"cli":"claude","slot":""}`), id); rec.Code != http.StatusBadRequest {
			t.Errorf("%s with a query: %d", path, rec.Code)
		}
	}
	for _, slot := range []cliworker.Slot{"", "2"} {
		st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, slot)
		if err != nil || !st.LoggedIn {
			t.Fatalf("slot %q lost its sign-in to a refused request: %+v, %v", slot, st, err)
		}
	}
	for slot, dir := range dirs {
		for _, call := range authCalls(t, dir) {
			if call != "auth status" {
				t.Fatalf("slot %q: a refused request ran %q", slot, call)
			}
		}
	}
}

func TestNodeLoginPathsAndQueriesAreStrict(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	id := cliworker.IdentityForTest(1)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)
	right := "attempt=" + strconv.FormatInt(attempt, 10)
	bad := []string{
		"slot=2&slot=3&" + right, "slot=x&" + right, "slot=s1&" + right, "foo=1&" + right,
		"attempt=01", "attempt=%2B1", "attempt=-1", "attempt=0", "attempt=1&attempt=2", "attempt=99999999999999999999", "attempt=%zz", "attempt=1.0", "attempt=",
		right + "&" + right,
	}
	for _, q := range bad {
		for _, r := range []struct{ method, path, body string }{
			{"GET", "/logins/1/claude", ""},
			{"DELETE", "/logins/1/claude", ""},
			{"POST", "/logins/1/claude/code", `{"code":"wrong-code"}`},
		} {
			if rec := n.do(r.method, r.path, q, strings.NewReader(r.body), id); rec.Code != http.StatusBadRequest {
				t.Errorf("%s %s?%s: %d %s", r.method, r.path, q, rec.Code, rec.Body.String())
			}
		}
	}
	for _, r := range []struct{ method, path, body string }{{"DELETE", "/logins/1/claude", ""}, {"POST", "/logins/1/claude/code", `{"code":"wrong-code"}`}} {
		if rec := n.do(r.method, r.path, "", strings.NewReader(r.body), id); rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s with no attempt: %d", r.method, r.path, rec.Code)
		}
	}
	for _, q := range []string{right, "slot=2&" + right, "x=1", "slot=s1", "slot=x", "slot=2&slot=3", "slot=%zz"} {
		if rec := n.do("GET", "/status/1/claude", q, nil, id); rec.Code != http.StatusBadRequest {
			t.Errorf("status?%s: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	if rec := n.do("GET", "/logins/1/claude", "slot=2&"+right, nil, id); rec.Code != http.StatusNotFound || errorCode(t, rec) != "no_login" {
		t.Errorf("another slot: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"code":"x","extra":1}`, `{}`, `{"code":"a"} {}`, `{"Code":"a"}`, `{"code":1}`, ``} {
		if rec := n.do("POST", "/logins/1/claude/code", right, strings.NewReader(body), id); rec.Code != http.StatusBadRequest {
			t.Errorf("code body %q: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginWaiting)
}

func TestNodeLoginCodeIsCheckedOnTheNodeBeforeItIsWritten(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	id := cliworker.IdentityForTest(1)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	attempt := cliworker.AttemptOf(n.startLogin(t, cliworker.Claude, "").StartedAt)
	q := "attempt=" + strconv.FormatInt(attempt, 10)
	for name, code := range map[string]string{"empty": "", "too long": strings.Repeat("a", 513), "a newline": `a\nb`, "a space": "a b", "not ascii": "é"} {
		rec := n.do("POST", "/logins/1/claude/code", q, strings.NewReader(`{"code":"`+code+`"}`), id)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "bad_code" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginWaiting)
	if rec := n.do("POST", "/logins/1/claude/code", q, strings.NewReader(`{"code":"`+strings.Repeat("a", 512)+`"}`), id); rec.Code != http.StatusNoContent {
		t.Fatalf("a 512 byte code: %d %s", rec.Code, rec.Body.String())
	}
	info := n.loginState(t, cliworker.Claude, "", attempt, cliworker.LoginFailed)
	if got, err := os.ReadFile(filepath.Join(dir, "login-line-length")); err != nil || string(got) != "512" {
		t.Fatalf("the whole line did not reach the CLI: %q %v", got, err)
	}
	if strings.Contains(info.Message, "Invalid code") {
		t.Fatalf("the CLI's own words reached the reply: %+v", info)
	}
}

func TestNodeStalledCodeWriteHoldsNothingBack(t *testing.T) {
	h := newNode(t, nil)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	a := nacct(1)
	l, err := h.w.StartLogin(a, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	attempt := l.AttemptForTest()
	release := l.HoldCodeWriteForTest()
	queued := make(chan error, 1)
	go func() {
		queued <- h.w.NodeSubmitLoginCode(a, cliworker.Claude, "", attempt, clitest.GoodCode)
	}()
	select {
	case err := <-queued:
		t.Fatalf("the write did not wait for the hold: %v", err)
	case <-time.After(150 * time.Millisecond):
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
	if err := <-queued; !errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("a code queued behind a cancelled login: %v", err)
	}
}

func TestNodeCancelEndsThePostLoginStatusRun(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{StatusSleepMS: 30_000})
	a := nacct(1)
	l, err := h.w.StartLogin(a, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	attempt := l.AttemptForTest()
	if err := n.client.NodeSubmitLoginCode(t.Context(), a, cliworker.Claude, "", attempt, clitest.GoodCode); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the status run to start", func() bool {
		_, err := os.Stat(filepath.Join(dir, clitest.StatusStarted))
		return err == nil
	})
	if err := n.client.NodeCancelLogin(t.Context(), a, cliworker.Claude, "", attempt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the login stayed on its status run after a cancel")
	}
	if info := l.Info(); info.State != cliworker.LoginCancelled {
		t.Fatalf("info = %+v", info)
	}
	if _, err := os.Stat(filepath.Join(dir, clitest.StatusFinished)); err == nil {
		t.Fatal("the status run went on to its end")
	}
}

func TestNodeLogoutRemovesOnlyThatSlotAndIsRecorded(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	ctx, a := t.Context(), nacct(1)
	other := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	clitest.SignIn(t, "claude", other)
	dir := h.prep(t, cliworker.Claude, "2", clitest.Scenario{RecordsDir: h.w.StateDirForTest(), LogoutSleepMS: 1500})
	clitest.SignIn(t, "claude", dir)
	done := make(chan error, 1)
	go func() { done <- n.client.NodeLogout(ctx, a, cliworker.Claude, "2") }()
	eventually(t, "the logout CLI to start", func() bool {
		_, err := os.Stat(filepath.Join(dir, clitest.LogoutStarted))
		return err == nil
	})
	calls := clitest.AuthCalls(t, dir)
	if len(calls) != 1 || calls[0].Args[1] != "logout" || len(calls[0].Records) != 1 || !strings.HasPrefix(calls[0].Records[0], "login-claude-2-") {
		t.Fatalf("the logout CLI's records: %+v", calls)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if st, err := n.client.NodeStatus(ctx, a, cliworker.Claude, "2"); err != nil || st.LoggedIn {
		t.Fatalf("slot 2 after logout = %+v, %v", st, err)
	}
	if st, err := n.client.NodeStatus(ctx, a, cliworker.Claude, ""); err != nil || !st.LoggedIn {
		t.Fatalf("the default slot after another slot's logout = %+v, %v", st, err)
	}
	eventually(t, "the records to be removed", func() bool { return len(recordsOf(t, h)) == 0 })
	if err := n.client.NodeLogout(ctx, a, cliworker.Codex, ""); err != nil {
		t.Fatalf("a logout with nothing to remove: %v", err)
	}
}

func TestNodeLogoutOfAnUnknownAccountCreatesNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	before := treeOf(t, h.state)
	if err := n.client.NodeLogout(t.Context(), nacct(1), cliworker.Claude, "2"); err != nil {
		t.Fatal(err)
	}
	if after := treeOf(t, h.state); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("a logout created files:\n%v\n%v", before, after)
	}
}

func TestNodeLoginAttemptsAreStrictlyIncreasingWhateverTheClockDoes(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	frozen := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	now := frozen
	defer cliworker.SetLoginClockForTest(func() time.Time { return now })()
	var last int64
	for i, step := range []time.Duration{0, 0, -time.Hour, 0, time.Second} {
		now = frozen.Add(step)
		cli := []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok}[i%3]
		slot := cliworker.Slot(strconv.Itoa(2 + i))
		h.prep(t, cli, slot, clitest.Scenario{})
		attempt := cliworker.AttemptOf(n.startLogin(t, cli, slot).StartedAt)
		if attempt <= last {
			t.Fatalf("start %d got attempt %d after %d", i, attempt, last)
		}
		last = attempt
	}
}

func TestNodeCodeForAClosedInputIsAMissingLoginAndTheContainersIsUnchanged(t *testing.T) {
	h := newNode(t, nil)
	h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	l, err := h.w.StartLogin(nacct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	l.BreakInputForTest()
	if err := h.w.NodeSubmitLoginCode(nacct(1), cliworker.Claude, "", l.AttemptForTest(), clitest.GoodCode); !errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("a code written to a closed pipe: %v", err)
	}
	c := newHarness(t, nil)
	c.introduce(t, 1, 2)
	cl, err := c.w.StartLogin(acct(1), cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	cl.BreakInputForTest()
	if err := c.w.SubmitLoginCode(acct(1), cliworker.Claude, "", clitest.GoodCode); err == nil || errors.Is(err, cliworker.ErrNoLogin) {
		t.Fatalf("the container worker's error for a closed pipe changed: %v", err)
	}
}

func TestNodeWithDamagedPairingStateRefusesEveryLoginRoute(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	newNodeAt(t, state, work, nil).w.Close()
	if err := os.WriteFile(filepath.Join(state, "identity"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newNodeAt(t, state, work, nil)
	n := newNodeAPI(t, h)
	ctx, a := t.Context(), nacct(1)
	calls := map[string]error{
		"start":  func() error { _, err := n.client.NodeStartLogin(ctx, a, cliworker.Claude, ""); return err }(),
		"poll":   func() error { _, err := n.client.NodeLogin(ctx, a, cliworker.Claude, "", 0); return err }(),
		"code":   n.client.NodeSubmitLoginCode(ctx, a, cliworker.Claude, "", 5, "abc"),
		"cancel": n.client.NodeCancelLogin(ctx, a, cliworker.Claude, "", 5),
		"status": func() error { _, err := n.client.NodeStatus(ctx, a, cliworker.Claude, ""); return err }(),
		"logout": n.client.NodeLogout(ctx, a, cliworker.Claude, ""),
	}
	for call, err := range calls {
		if !errors.Is(err, cliworker.ErrNodeState) {
			t.Errorf("%s: %v", call, err)
		}
	}
}

func TestNodeLoginStartFailureTextIsFixed(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "helper-is-gone")
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { cfg.Helper = gone })
	n := newNodeAPI(t, h)
	info := n.startLogin(t, cliworker.Claude, "")
	if info.State != cliworker.LoginFailed || info.Message == "" || strings.Contains(info.Message, gone) || strings.Contains(info.Message, "no such file") {
		t.Fatalf("info = %+v", info)
	}
}

func TestNodeCancelledLoginRequestsStartAndSayNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	id := cliworker.IdentityForTest(1)
	dir := h.prep(t, cliworker.Claude, "", clitest.Scenario{})
	clitest.SignIn(t, "claude", dir)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, r := range []struct{ method, path, body string }{
		{"POST", "/logins", `{"user":1,"cli":"claude","slot":""}`},
		{"GET", "/status/1/claude", ""},
		{"POST", "/logout", `{"user":1,"cli":"claude","slot":""}`},
	} {
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body)).WithContext(gone)
		req.Header.Set("X-Taskto-Identity", id)
		rec := httptest.NewRecorder()
		n.handler.ServeHTTP(rec, req)
		if rec.Body.Len() != 0 {
			t.Errorf("%s %s answered a request that was gone: %d %s", r.method, r.path, rec.Code, rec.Body.String())
		}
	}
	if _, ok := h.w.Login(nacct(1), cliworker.Claude, ""); ok {
		t.Error("a cancelled start began a login")
	}
	if st, err := n.client.NodeStatus(t.Context(), nacct(1), cliworker.Claude, ""); err != nil || !st.LoggedIn {
		t.Fatalf("a cancelled logout signed the slot out: %+v, %v", st, err)
	}
}
