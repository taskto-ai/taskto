//go:build unix

package cliaccounts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

func (e *turnEnv) onComputer(handle string, slot int) (*fakeComputer, int64) {
	e.t.Helper()
	e.addAccount(e.owner.id, cliworker.Claude, slot, "connected")
	c, node := e.computer(e.owner.id)
	expect(e.t, e.owner.patch(handle, map[string]any{"node_id": node}), http.StatusOK)
	return c, node
}

func (e *turnEnv) watching(handle string) bool {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	return e.svc.watching[watchKey{e.owner.id, mustHandle(handle)}]
}

func (c *fakeComputer) loginReplyOf(info cliworker.LoginInfo) func(nodeCall) (int, string, bool) {
	return func(call nodeCall) (int, string, bool) {
		if call.method == http.MethodGet && strings.HasPrefix(call.path, "/logins/") {
			b, _ := json.Marshal(info)
			return 200, string(b), true
		}
		return 0, "", false
	}
}

func TestALabelPatchUsesTheGatesOfThePlacementItWrites(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, node := e.onComputer("claude", 1)
	h := e.hooked()
	h.unavailable = true
	unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.owner.patch("claude", map[string]any{"label": "fresh"}) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = NULL WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	unlock()
	rec := <-done
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINotInstalled) {
		t.Fatalf("code = %s", got)
	}
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.label == "fresh" || got.node == node {
		t.Fatalf("a label was written to a server account whose CLI is gone: %+v", got)
	}
}

func TestMovingToAComputerDoesNotAskTheServersWorker(t *testing.T) {
	e := newTurnEnv(t)
	h := e.hooked()
	h.unavailable = true
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	asked := h.calls.Load()
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if h.calls.Load() != asked {
		t.Fatalf("the server's worker was asked %d times by a move to a computer", h.calls.Load()-asked)
	}
}

func TestAPollAndAListWriteNothingForAComputersLogin(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	c.setState(cliworker.LoginConnected)
	expect(t, e.owner.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusOK)
	e.owner.list()
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a GET made the account")
	}
	e.addAccount(e.owner.id, cliworker.Claude, 3, "reconnect")
	expect(t, e.owner.patch("claude-3", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.do(http.MethodPost, base+"/claude-3/login", nil), http.StatusOK)
	expect(t, e.owner.do(http.MethodGet, base+"/claude-3/login", nil), http.StatusOK)
	e.owner.list()
	if got := e.rowOf(e.owner.id, cliworker.Claude, 3); got.state != Reconnect {
		t.Fatalf("a GET connected an account: %+v", got)
	}
	e.tick(e.owner.id, mustHandle("claude-2"))
	if !e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("the watcher did not make the account")
	}
}

func TestACheckOfAReplacedGenerationChangesNothingOfTheCurrentOne(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, a := e.onComputer("claude", 1)
	tgt, err := e.svc.loginTarget(t.Context(), e.owner.id, ref{cli: cliworker.Claude})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a}), http.StatusOK)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected' WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.loggedIn = false
	c.mu.Unlock()
	rec := httptest.NewRecorder()
	e.svc.handleCheck(rec, httptest.NewRequest(http.MethodPost, base+"/claude/check", nil), e.owner.id, ref{cli: cliworker.Claude}, tgt)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected {
		t.Fatalf("a check of an earlier generation changed the account: %+v", got)
	}
}

func TestADelayedNegativeCheckDoesNotUndoANewerLogin(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, _ := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	c.mu.Lock()
	c.loggedIn = false
	var begun atomic.Bool
	c.override = func(call nodeCall) (int, string, bool) {
		if strings.HasPrefix(call.path, "/status/") && begun.CompareAndSwap(false, true) {
			c.setState(cliworker.LoginConnected)
			e.tick(e.owner.id, mustHandle("claude"))
		}
		return 0, "", false
	}
	c.mu.Unlock()
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected {
		t.Fatalf("a negative status that began before a login settled undid it: %+v", got)
	}
}

func TestACheckWritesNeedTheComputerToStillServeAWorkspace(t *testing.T) {
	for name, tc := range map[string]struct {
		before   string
		loggedIn bool
		want     State
	}{
		"a positive status": {"reconnect", true, Reconnect},
		"a negative status": {"connected", false, Connected},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			c, a := e.onComputer("claude", 1)
			if _, err := e.db.Exec(`UPDATE cli_accounts SET state = ? WHERE user_id = ?`, tc.before, e.owner.id); err != nil {
				t.Fatal(err)
			}
			c.mu.Lock()
			c.loggedIn = tc.loggedIn
			c.override = func(call nodeCall) (int, string, bool) {
				if strings.HasPrefix(call.path, "/status/") {
					if _, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, a); err != nil {
						t.Error(err)
					}
				}
				return 0, "", false
			}
			c.mu.Unlock()
			expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
			if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != tc.want {
				t.Fatalf("a computer with no workspace changed the account: %+v", got)
			}
		})
	}
}

func TestALoginReplyOfAnotherWorkerAttemptDoesNotSettle(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	other := cliworker.LoginInfo{CLI: cliworker.Claude, Slot: "2", State: cliworker.LoginConnected, NeedsCode: true, StartedAt: time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)}
	c.mu.Lock()
	c.override = c.loginReplyOf(other)
	c.mu.Unlock()
	e.tick(e.owner.id, mustHandle("claude-2"))
	if e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("a connected reply of an earlier worker attempt settled the new one")
	}
	other.StartedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c.mu.Lock()
	c.override = c.loginReplyOf(other)
	c.mu.Unlock()
	e.tick(e.owner.id, mustHandle("claude-2"))
	if !e.hasRow(e.owner.id, cliworker.Claude, 2) {
		t.Fatal("the reply of the attempt that was started did not settle")
	}
}

func TestDisconnectingASavedComputerAccountEndsItsAttempt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, _ := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	polls := c.count(http.MethodGet, "/logins/")
	expect(t, e.owner.do(http.MethodGet, base+"/claude/login", nil), http.StatusNotFound)
	if c.count(http.MethodGet, "/logins/") != polls {
		t.Fatal("the disconnected account's attempt was still polled on the computer")
	}
	if e.svc.pinnedNode(e.owner.id, ref{cli: cliworker.Claude}) != 0 {
		t.Fatal("the attempt outlived the account")
	}
}

func TestADisconnectedRowlessWatchEndsWithoutAskingTheServer(t *testing.T) {
	e := newTurnEnv(t)
	h := e.hooked()
	e.svc.poll = 10 * time.Millisecond
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	eventually(t, "the watcher ends", func() bool { return !e.watching("claude-2") })
	if h.calls.Load() != 0 {
		t.Fatalf("a watch of a disconnected computer login asked the server's worker %d times", h.calls.Load())
	}
	polls := c.count(http.MethodGet, "/logins/")
	time.Sleep(100 * time.Millisecond)
	if c.count(http.MethodGet, "/logins/") != polls {
		t.Fatal("the computer was polled after the disconnect")
	}
}

func TestAnOlderFinalReplyDoesNotEndTheNewerWatch(t *testing.T) {
	e := newTurnEnv(t)
	e.svc.poll = 10 * time.Millisecond
	c, node := e.computer(e.owner.id)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.mu.Lock()
	c.state = cliworker.LoginConnected
	c.override = func(call nodeCall) (int, string, bool) {
		if call.method == http.MethodGet && strings.HasPrefix(call.path, "/logins/") {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		return 0, "", false
	}
	c.mu.Unlock()
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	<-entered
	e.svc.mu.Lock()
	e.svc.attempts++
	e.svc.logins[watchKey{e.owner.id, mustHandle("claude-2")}] = loginPin{node: node, attempt: e.svc.attempts, started: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e.svc.begun[watchKey{e.owner.id, mustHandle("claude-2")}] = begin{e.svc.clock(), e.svc.attempts}
	e.svc.mu.Unlock()
	close(release)
	eventually(t, "the newer attempt settles", func() bool { return e.hasRow(e.owner.id, cliworker.Claude, 2) })
}

func TestARemovedComputerIsGoneNotOffline(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	e.svc.SetNodes(nil)
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 5 WHERE id = ?`, node); err != nil {
		t.Fatal(err)
	}
	rec := e.owner.do(http.MethodGet, base+"/claude-2/login", nil)
	expect(t, rec, http.StatusNotFound)
	if got := errorCode(t, rec); got != string(apierr.CodeNotFound) {
		t.Fatalf("a removed computer with no link: code = %s", got)
	}
}

func TestASettleNeedsTheOwnerToStillBeActive(t *testing.T) {
	for name, existing := range map[string]bool{"a new slot": false, "an existing account": true} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			handle, slot := "claude-2", 2
			var c *fakeComputer
			var a int64
			if existing {
				handle, slot = "claude", 1
				c, _ = e.onComputer(handle, slot)
				expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
			} else {
				c, a = e.computer(e.owner.id)
				expect(t, e.startOn(e.owner, handle, a), http.StatusOK)
			}
			c.mu.Lock()
			c.state = cliworker.LoginConnected
			c.override = func(call nodeCall) (int, string, bool) {
				if strings.HasPrefix(call.path, "/status/") {
					if _, err := e.db.Exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, e.owner.id); err != nil {
						t.Error(err)
					}
				}
				return 0, "", false
			}
			c.mu.Unlock()
			e.tick(e.owner.id, mustHandle(handle))
			if existing {
				if got := e.rowOf(e.owner.id, cliworker.Claude, slot); got.state != Reconnect {
					t.Fatalf("a disabled owner's account was connected: %+v", got)
				}
			} else if e.hasRow(e.owner.id, cliworker.Claude, slot) {
				t.Fatal("a disabled owner's account was made")
			}
		})
	}
}

func TestAListIsBuiltFromOneGenerationOfTheAccount(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, a := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.mu.Lock()
	c.override = func(call nodeCall) (int, string, bool) {
		if call.method == http.MethodGet && strings.HasPrefix(call.path, "/logins/") {
			first := false
			once.Do(func() { first = true })
			if first {
				close(entered)
				<-release
				info := cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginWaiting, NeedsCode: true, StartedAt: time.Now(), URL: "https://claude.ai/old-generation"}
				b, _ := json.Marshal(info)
				return 200, string(b), true
			}
		}
		return 0, "", false
	}
	c.mu.Unlock()
	listed := make(chan Account, 1)
	go func() { listed <- e.owner.account(cliworker.Claude) }()
	<-entered
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a, "label": "fresh"}), http.StatusOK)
	close(release)
	acct := <-listed
	if acct.Label != "fresh" || (acct.Login != nil && acct.Login.URL == "https://claude.ai/old-generation") {
		t.Fatalf("the reply combined the new generation with the old one's login: %+v", acct)
	}
}

func TestAGrantOfAnotherMemberDoesNotMakeAComputerLive(t *testing.T) {
	e := newTurnEnv(t)
	c, node := e.computer(e.owner.id)
	if _, err := e.db.Exec(`DROP TRIGGER node_workspaces_owner_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE node_workspaces SET user_id = ? WHERE node_id = ?`, e.other.id, node); err != nil {
		t.Fatal(err)
	}
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusNotFound)
	if len(c.all()) != 0 {
		t.Fatal("a computer whose only grant names another member was used")
	}
}

func TestFollowUpsOnAComputerAreOffWhenCLIWorkersAre(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, _ := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	asked := len(c.all())
	e.svc.mode = Off
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"poll":   e.owner.do(http.MethodGet, base+"/claude/login", nil),
		"code":   e.owner.do(http.MethodPost, base+"/claude/login/code", map[string]string{"code": "x"}),
		"cancel": e.owner.do(http.MethodDelete, base+"/claude/login", nil),
		"check":  e.owner.do(http.MethodPost, base+"/claude/check", nil),
	} {
		expect(t, rec, http.StatusConflict)
		if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersOff) {
			t.Fatalf("%s: code = %s", name, got)
		}
	}
	if len(c.all()) != asked {
		t.Fatal("a request reached the computer while CLI workers are off")
	}
}

func TestDisconnectingARowlessAttemptIsOffWhenCLIWorkersAre(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	e.svc.mode = Off
	rec := e.owner.do(http.MethodDelete, base+"/claude-2", nil)
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersOff) {
		t.Fatalf("code = %s", got)
	}
	if e.svc.pinnedNode(e.owner.id, mustHandle("claude-2")) != node {
		t.Fatal("a refused disconnect dropped the attempt")
	}
}

func TestAServerAccountAnswersItsGatesBeforeItsBodyAndWithoutTheAccountLock(t *testing.T) {
	answer := func(e *turnEnv, method, path, body string) *httptest.ResponseRecorder {
		out := make(chan *httptest.ResponseRecorder, 1)
		go func() { out <- e.owner.raw(method, path, body) }()
		select {
		case rec := <-out:
			return rec
		case <-time.After(2 * time.Second):
			e.t.Fatalf("%s %s waited for the account lock", method, path)
			return nil
		}
	}
	t.Run("the CLI is missing", func(t *testing.T) {
		e := newTurnEnv(t)
		h := e.hooked()
		h.unavailable = true
		e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
		unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
		defer unlock()
		for name, req := range map[string][3]string{
			"start with a bad body": {http.MethodPost, base + "/claude/login", "{"},
			"start":                 {http.MethodPost, base + "/claude/login", ""},
			"poll":                  {http.MethodGet, base + "/claude/login", ""},
			"code":                  {http.MethodPost, base + "/claude/login/code", "{"},
			"cancel":                {http.MethodDelete, base + "/claude/login", ""},
			"check":                 {http.MethodPost, base + "/claude/check", ""},
			"label":                 {http.MethodPatch, base + "/claude", `{"label":"x"}`},
			"disconnect":            {http.MethodDelete, base + "/claude", ""},
		} {
			rec := answer(e, req[0], req[1], req[2])
			expect(t, rec, http.StatusServiceUnavailable)
			if got := errorCode(t, rec); got != string(apierr.CodeCLINotInstalled) {
				t.Fatalf("%s: code = %s", name, got)
			}
		}
		expect(t, answer(e, http.MethodPatch, base+"/claude", "{"), http.StatusBadRequest)
	})
	for name, tc := range map[string]struct {
		mode Mode
		code apierr.Code
	}{
		"workers off":               {Off, apierr.CodeCLIWorkersOff},
		"local mode with two users": {Local, apierr.CodeCLIWorkersNoBoundary},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
			e.svc.mode = tc.mode
			for _, req := range [][3]string{
				{http.MethodPost, base + "/claude/login", "{"},
				{http.MethodPatch, base + "/claude", "{"},
				{http.MethodPost, base + "/claude/login/code", "{"},
			} {
				rec := answer(e, req[0], req[1], req[2])
				expect(t, rec, http.StatusConflict)
				if got := errorCode(t, rec); got != string(tc.code) {
					t.Fatalf("%s %s: code = %s", req[0], req[1], got)
				}
			}
		})
	}
}

func TestAComputersMissingCLIAnswersWithItsOwnCode(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
	c.mu.Lock()
	c.override = func(nodeCall) (int, string, bool) {
		return 503, `{"error":"x","code":"unavailable"}`, true
	}
	c.mu.Unlock()
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"poll":  e.owner.do(http.MethodGet, base+"/claude-2/login", nil),
		"check": e.owner.do(http.MethodPost, base+"/claude-2/check", nil),
	} {
		expect(t, rec, http.StatusServiceUnavailable)
		if got := errorCode(t, rec); got != string(apierr.CodeCLINotOnComputer) {
			t.Fatalf("%s: code = %s", name, got)
		}
	}
}

func TestAServerAttemptDoesNotFollowTheSlotToAComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	polls := c.count(http.MethodGet, "/logins/")
	if !e.tick(e.owner.id, mustHandle("claude")) {
		t.Fatal("the watch of a server sign-in followed the slot to a computer")
	}
	if c.count(http.MethodGet, "/logins/") != polls {
		t.Fatal("a server sign-in's watch polled the computer")
	}
}

func TestAQueuedDisconnectDoesNotDeleteAPlacementThatReplacedIt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, a := e.onComputer("claude", 1)
	_, b := e.computer(e.owner.id)
	h := e.hooked()
	h.unavailable = true
	unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.owner.do(http.MethodDelete, base+"/claude", nil) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = ? WHERE user_id = ?`, b, e.owner.id); err != nil {
		t.Fatal(err)
	}
	unlock()
	<-done
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.node != b || got.node == a {
		t.Fatalf("a disconnect that found the account on one computer removed its replacement: %+v", got)
	}
}

func TestAServerLoginCannotRecreateAnAccountDisconnectedOnAComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	started := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	waiting := cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginWaiting, NeedsCode: true, StartedAt: started}
	h.afterStart = &waiting
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	_, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	done := waiting
	done.State = cliworker.LoginConnected
	h.setInfo(&done)
	expect(t, e.owner.do(http.MethodGet, base+"/claude/login", nil), http.StatusOK)
	if e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("a server login that began before the move recreated the disconnected account")
	}
}

func TestADelayedPositiveCheckKeepsTheMethodOfANewerLogin(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, _ := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	var begun atomic.Bool
	c.mu.Lock()
	c.override = func(call nodeCall) (int, string, bool) {
		if strings.HasPrefix(call.path, "/status/") && begun.CompareAndSwap(false, true) {
			c.setState(cliworker.LoginConnected)
			e.tick(e.owner.id, mustHandle("claude"))
			return 200, `{"logged_in":true,"method":"earlier"}`, true
		}
		return 0, "", false
	}
	c.mu.Unlock()
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Connected || got.authMethod != "claude.ai" {
		t.Fatalf("a positive status that began before a login settled replaced its method: %+v", got)
	}
}

type blockedBody struct{ release chan struct{} }

func (b blockedBody) Read([]byte) (int, error) {
	<-b.release
	return 0, io.EOF
}

func TestAStartOnAnExistingAccountOrWithNoBodyAnswersItsGateWithoutReadingAny(t *testing.T) {
	for name, tc := range map[string]struct {
		tune   func(e *turnEnv, h *hookWorker)
		status int
	}{
		"the CLI is missing":        {func(_ *turnEnv, h *hookWorker) { h.unavailable = true }, http.StatusServiceUnavailable},
		"workers off":               {func(e *turnEnv, _ *hookWorker) { e.svc.mode = Off }, http.StatusConflict},
		"local mode with two users": {func(e *turnEnv, _ *hookWorker) { e.svc.mode = Local }, http.StatusConflict},
	} {
		for kind, existing := range map[string]bool{"an existing account": true, "a new slot with no body": false} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				e := newTurnEnv(t)
				h := e.hooked()
				if existing {
					e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
				}
				tc.tune(e, h)
				release := make(chan struct{})
				defer close(release)
				var body io.Reader = blockedBody{release}
				if !existing {
					body = http.NoBody
				}
				r := httptest.NewRequest(http.MethodPost, base+"/claude/login", body)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				r.AddCookie(e.owner.cookie)
				out := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					rec := httptest.NewRecorder()
					e.h.ServeHTTP(rec, r)
					out <- rec
				}()
				select {
				case rec := <-out:
					expect(t, rec, tc.status)
				case <-time.After(2 * time.Second):
					t.Fatal("the start read its body before answering its gate")
				}
			})
		}
	}
}

func TestAComputersAccountNamingTheServerIsAConflictNotTheServersGate(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.onComputer("claude", 1)
	h := e.hooked()
	h.unavailable = true
	rec := e.owner.do(http.MethodPost, base+"/claude/login", map[string]any{"node_id": nil})
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIAccountElsewhere) {
		t.Fatalf("code = %s", got)
	}
}

func TestMovingToAComputerNeedsNoServerOneUserRule(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	e.svc.mode = Local
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.node != node {
		t.Fatalf("row = %+v", got)
	}
}

func TestAListDoesNotAttachTheLoginOfAnEarlierGeneration(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	_, a := e.onComputer("claude", 1)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/login", nil), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": a, "label": "fresh"}), http.StatusOK)
	acct := e.owner.account(cliworker.Claude)
	if acct.Label != "fresh" || acct.Login != nil {
		t.Fatalf("the list attached the earlier generation's sign-in: %+v", acct)
	}
}

func TestAStaleDisconnectKeepsTheSignInOfThePlacementThatReplacedIt(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.onComputer("claude", 1)
	_, b := e.computer(e.owner.id)
	h := e.hooked()
	h.unavailable = true
	key := watchKey{e.owner.id, ref{cli: cliworker.Claude}}
	unlock := e.svc.lockAccount(key)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.owner.do(http.MethodDelete, base+"/claude", nil) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = ? WHERE user_id = ?`, b, e.owner.id); err != nil {
		t.Fatal(err)
	}
	moved := e.rowOf(e.owner.id, cliworker.Claude, 1)
	e.svc.mu.Lock()
	e.svc.attempts++
	e.svc.logins[key] = loginPin{node: b, row: moved.pin(), attempt: e.svc.attempts}
	e.svc.mu.Unlock()
	unlock()
	<-done
	if got := e.svc.pinOf(key); got.attempt == 0 || got.row != moved.pin() {
		t.Fatalf("a disconnect that found the account on another computer ended the sign-in of its replacement: %+v", got)
	}
}

func TestAStartThatLosesItsAccountWhileReadingItsBodyIsGatedForTheServer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	h := e.hooked()
	e.onComputer("claude", 1)
	e.svc.mode = Local
	asked := h.calls.Load()
	release := make(chan struct{})
	r := httptest.NewRequest(http.MethodPost, base+"/claude/login", blockedBody{release})
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(e.owner.cookie)
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		out <- rec
	}()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	close(release)
	rec := <-out
	expect(t, rec, http.StatusConflict)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIWorkersNoBoundary) {
		t.Fatalf("code = %s", got)
	}
	if h.calls.Load() != asked {
		t.Fatalf("the server's worker started a sign-in that its one-user rule refuses: %d", h.calls.Load()-asked)
	}
}

func TestAMoveToAComputerFromAnUnusableServerNeverAsksTheServersWorker(t *testing.T) {
	e := newTurnEnv(t)
	h := e.hooked()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	_, node := e.computer(e.owner.id)
	e.svc.mode = Local
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if h.checked.Load() != 0 || h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times for its CLI and %d times for a login", h.checked.Load(), h.calls.Load())
	}
}
