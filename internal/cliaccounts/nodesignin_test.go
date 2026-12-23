//go:build unix

package cliaccounts

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func (c *fakeComputer) answers(suffix string, status int, body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.override = func(call nodeCall) (int, string, bool) {
		return status, body, strings.HasSuffix(call.path, suffix)
	}
}

func (e *turnEnv) loginOf(handle string) cliworker.LoginInfo {
	e.t.Helper()
	rec := e.owner.do(http.MethodGet, base+"/"+handle+"/login", nil)
	expect(e.t, rec, http.StatusOK)
	var info cliworker.LoginInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		e.t.Fatal(err)
	}
	return info
}

func TestAFailedSignInOnAComputerSaysWhy(t *testing.T) {
	const older = `{"error":"no","code":"not_found"}`
	for name, tc := range map[string]struct {
		state  cliworker.LoginState
		status int
		body   string
		want   cliworker.LoginReason
	}{
		"a computer that says":              {cliworker.LoginFailed, 200, `{"reason":"cli_refused"}`, cliworker.LoginCLIRefused},
		"an older computer":                 {cliworker.LoginFailed, 404, older, ""},
		"an older computer, out of time":    {cliworker.LoginExpired, 404, older, cliworker.LoginTimedOut},
		"a computer that showed no link":    {cliworker.LoginExpired, 200, `{"reason":"link_not_recognised"}`, cliworker.LoginLinkNotRecognised},
		"a reason that is not on the list":  {cliworker.LoginFailed, 200, `{"reason":"your password is x"}`, ""},
		"a sign-in that is still waiting":   {cliworker.LoginWaiting, 200, `{"reason":"cli_refused"}`, ""},
		"a sign-in that already is through": {cliworker.LoginConnected, 200, `{"reason":"cli_refused"}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			c, node := e.computer(e.owner.id)
			expect(t, e.startOn(e.owner, "claude", node), http.StatusOK)
			c.answers("/reason", tc.status, tc.body)
			c.setState(tc.state)
			if info := e.loginOf("claude"); info.State != tc.state || info.Reason != tc.want {
				t.Fatalf("login = %+v, want the reason %q", info, tc.want)
			}
		})
	}
}

func TestASignInThatFailsAtOnceSaysWhyInTheAnswerToItsStart(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	c.mu.Lock()
	c.override = func(call nodeCall) (int, string, bool) {
		switch {
		case call.path == "/logins":
			return http.StatusOK, `{"cli":"claude","state":"failed","url_trusted":false,"needs_code":true,"started_at":"2026-01-01T00:00:00Z"}`, true
		case strings.HasSuffix(call.path, "/reason"):
			return http.StatusOK, `{"reason":"not_started"}`, true
		}
		return 0, "", false
	}
	c.mu.Unlock()
	rec := e.startOn(e.owner, "claude", node)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reason":"not_started"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestASignInBesideOneOnTheComputerItselfHasItsOwnCode(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	c.answers("/logins", http.StatusConflict, `{"error":"x","code":"login_in_progress"}`)
	rec := e.startOn(e.owner, "claude", node)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"cli_login_in_progress"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func (e *turnEnv) checkOn(c *client, handle string, body any) int {
	return c.do(http.MethodPost, base+"/"+handle+"/check", body).Code
}

func TestAFirstSignInFinishedOnTheComputerIsSavedByTheCheck(t *testing.T) {
	for name, tc := range map[string]struct{ named bool }{
		"the check names the computer":                     {named: true},
		"the failed sign-in left the computer as a choice": {},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			h := e.hooked()
			c, node := e.computer(e.owner.id)
			body := map[string]any{}
			if tc.named {
				body["node_id"] = node
			} else {
				expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
				c.setState(cliworker.LoginFailed)
			}
			c.signedIn(false)
			if code := e.checkOn(e.owner, "claude-2", body); code != http.StatusOK || e.hasRow(e.owner.id, cliworker.Claude, 2) {
				t.Fatalf("a computer that says no made an account: %d", code)
			}
			c.signedIn(true)
			if code := e.checkOn(e.owner, "claude-2", body); code != http.StatusOK {
				t.Fatalf("check = %d", code)
			}
			if got := e.rowOf(e.owner.id, cliworker.Claude, 2); got.state != Connected || got.node != node || got.authMethod != "claude.ai" {
				t.Fatalf("row = %+v", got)
			}
			if h.calls.Load() != 0 {
				t.Fatalf("the server's worker was asked %d times", h.calls.Load())
			}
			if acct := e.owner.accountByID("claude-2"); acct.State != Connected || acct.NodeID == nil || *acct.NodeID != node {
				t.Fatalf("account = %+v", acct)
			}
		})
	}
}

func TestACheckCannotSaveAnAccountOnSomeoneElsesComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	if code := e.checkOn(e.other, "claude", map[string]any{"node_id": node}); code != http.StatusNotFound {
		t.Fatalf("check = %d", code)
	}
	if len(c.all()) != 0 || e.hasRow(e.other.id, cliworker.Claude, 1) {
		t.Fatalf("the computer was asked: %+v", c.all())
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, node); err != nil {
		t.Fatal(err)
	}
	if code := e.checkOn(e.owner, "claude", map[string]any{"node_id": node}); code != http.StatusNotFound || e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatalf("a removed computer: %d", code)
	}
}

func TestAFirstCheckWritesOnlyWhileTheComputerIsLiveAndTheChoiceStands(t *testing.T) {
	for name, meanwhile := range map[string]func(e *turnEnv, node int64){
		"the computer is removed": func(e *turnEnv, node int64) {
			if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, node); err != nil {
				e.t.Error(err)
			}
		},
		"the person disconnects": func(e *turnEnv, _ int64) {
			if rec := e.owner.do(http.MethodDelete, base+"/claude-2", nil); rec.Code != http.StatusNoContent {
				e.t.Errorf("disconnect = %d %s", rec.Code, rec.Body)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			c, node := e.computer(e.owner.id)
			expect(t, e.startOn(e.owner, "claude-2", node), http.StatusOK)
			c.mu.Lock()
			c.override = func(call nodeCall) (int, string, bool) {
				if strings.HasPrefix(call.path, "/status/") {
					meanwhile(e, node)
				}
				return 0, "", false
			}
			c.mu.Unlock()
			if code := e.checkOn(e.owner, "claude-2", nil); code >= http.StatusInternalServerError && code != http.StatusServiceUnavailable {
				t.Errorf("check = %d", code)
			}
			if e.hasRow(e.owner.id, cliworker.Claude, 2) {
				t.Fatal("the check saved the account all the same")
			}
		})
	}
}

func TestAFirstCheckBodyIsStrict(t *testing.T) {
	e := newTurnEnv(t)
	c, _ := e.computer(e.owner.id)
	for _, body := range []string{`null`, `[]`, `{"node":1}`, `{"node_id":"1"}`, `{"node_id":1,"node_id":2}`} {
		if rec := e.owner.raw(http.MethodPost, base+"/claude/check", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(c.all()) != 0 {
		t.Fatalf("the computer was asked: %+v", c.all())
	}
}

func TestAWaitingTurnGoesOnWhenTheCheckFindsTheSignInDoneOnTheComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	c, node := e.computer(e.owner.id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.startOn(e.owner, "claude", node), http.StatusOK)
	c.setState(cliworker.LoginFailed)
	c.signedIn(false)
	conv := e.conversation(e.owner)
	was := waitFor
	waitFor = 30 * time.Second
	t.Cleanup(func() { waitFor = was })
	waited := make(chan string, 1)
	go func() {
		_, _, body := e.post(conv, "/cli/wait", map[string]string{"cli": "claude"})
		waited <- body
	}()
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	select {
	case body := <-waited:
		t.Fatalf("the turn went on with a computer that is not signed in: %s", body)
	case <-time.After(300 * time.Millisecond):
	}
	c.signedIn(true)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	select {
	case body := <-waited:
		if !strings.Contains(body, `"connected"`) {
			t.Fatalf("wait = %s", body)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the turn still waits")
	}
	if acct := e.owner.accountByID("claude"); acct.State != Connected || acct.Login != nil {
		t.Fatalf("a connected account still shows its failed sign-in: %+v", acct)
	}
}

func TestACheckOnAComputerIsRefusedWhileTheWorkersAreOff(t *testing.T) {
	e := newTurnEnv(t)
	c, node := e.computer(e.owner.id)
	c.signedIn(true)
	e.svc.mode = Off
	rec := e.owner.do(http.MethodPost, base+"/claude/check", map[string]any{"node_id": node})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"cli_workers_off"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(c.all()) != 0 || e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatalf("the computer was asked: %+v", c.all())
	}
}

func TestAnAgentThatStaysOnTheServerIsNeverCheckedOnAComputer(t *testing.T) {
	e := newAgyTurnEnv(t)
	rec := e.owner.do(http.MethodPost, base+"/antigravity/check", map[string]any{"node_id": 7})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_server_only"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
