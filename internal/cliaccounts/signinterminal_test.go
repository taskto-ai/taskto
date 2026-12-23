//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

func refusedAs(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Fatalf("%v, want %s", err, code)
	}
}

func TestOnlyAnAccountThatSignsInOnThisComputerGetsASignInTerminal(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	for _, bad := range []string{"", "claude-1", "claude-0", "claude-10", "claude-s1", "claude ", "Claude", "opencode", "antigravity", "sh", "claude;sh"} {
		if _, _, _, err := e.svc.SignInOn(t.Context(), e.owner.id, node, bad); err == nil {
			t.Errorf("%q was taken", bad)
		} else {
			refusedAs(t, err, apierr.CodeBadRequest)
		}
	}
	_, _, _, err := e.svc.SignInOn(t.Context(), e.owner.id, 0, "claude")
	refusedAs(t, err, apierr.CodeBadRequest)
	for handle, want := range map[string]struct {
		cli    cliworker.CLI
		number int
	}{"claude": {cliworker.Claude, 1}, "codex-2": {cliworker.Codex, 2}, "grok-9": {cliworker.Grok, 9}} {
		if cli, number, _, err := e.svc.SignInOn(t.Context(), e.owner.id, node, handle); err != nil || cli != want.cli || number != want.number {
			t.Errorf("%s: %s %d %v", handle, cli, number, err)
		}
	}
	e.addAccount(e.owner.id, cliworker.Claude, 1, "reconnect")
	_, _, _, err = e.svc.SignInOn(t.Context(), e.owner.id, node, "claude")
	refusedAs(t, err, apierr.CodeCLIAccountElsewhere)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if _, _, _, err := e.svc.SignInOn(t.Context(), e.owner.id, node, "claude"); err != nil {
		t.Fatal(err)
	}
	e.svc.mode = Off
	_, _, _, err = e.svc.SignInOn(t.Context(), e.owner.id, node, "claude")
	refusedAs(t, err, apierr.CodeCLIWorkersOff)
	if err := e.svc.checkSignIn(t.Context(), e.owner.id, node, "claude", pin{}); err == nil {
		t.Fatal("checked with the workers off")
	}
	for _, call := range c.all() {
		if strings.HasPrefix(call.path, "/status/") {
			t.Fatalf("the computer was asked: %+v", call)
		}
	}
}

func TestAnEndedSignInTerminalConnectsAnAccountOnlyWhenTheComputerSaysSo(t *testing.T) {
	for name, saved := range map[string]bool{"a first sign-in": false, "a saved account": true} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.quiet()
			c, node := e.computer(e.owner.id)
			if saved {
				e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
				expect(t, e.owner.patch("claude-2", map[string]any{"node_id": node}), http.StatusOK)
				if _, err := e.db.Exec(`UPDATE cli_accounts SET state='reconnect' WHERE user_id=?`, e.owner.id); err != nil {
					t.Fatal(err)
				}
			}
			c.signedIn(false)
			if err := e.svc.checkSignIn(t.Context(), e.owner.id, node, "claude-2", pin{}); err != nil {
				t.Fatal(err)
			}
			if e.hasRow(e.owner.id, cliworker.Claude, 2) != saved || saved && e.rowOf(e.owner.id, cliworker.Claude, 2).state != Reconnect {
				t.Fatal("a computer that says no connected the account")
			}
			c.signedIn(true)
			if err := e.svc.checkSignIn(t.Context(), e.owner.id, node, "claude-2", pin{}); err != nil {
				t.Fatal(err)
			}
			if got := e.rowOf(e.owner.id, cliworker.Claude, 2); got.state != Connected || got.node != node {
				t.Fatalf("row = %+v", got)
			}
		})
	}
}

func TestTheCheckAfterASignInTerminalTouchesNoOtherPlaceOrPerson(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	c.signedIn(true)
	if err := e.svc.checkSignIn(t.Context(), e.other.id, node, "claude", pin{}); err == nil || e.hasRow(e.other.id, cliworker.Claude, 1) {
		t.Fatalf("someone else's computer: %v", err)
	}
	e.addAccount(e.owner.id, cliworker.Claude, 1, "reconnect")
	refusedAs(t, e.svc.checkSignIn(t.Context(), e.owner.id, node, "claude", pin{}), apierr.CodeCLIAccountElsewhere)
	if got := e.rowOf(e.owner.id, cliworker.Claude, 1); got.state != Reconnect || got.node != 0 {
		t.Fatalf("row = %+v", got)
	}
}

func TestTheCheckAfterASignInTerminalLeavesAnAccountDisconnectedMeanwhileAlone(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	c.signedIn(true)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	open := func() func(context.Context) error {
		if _, err := e.db.Exec(`UPDATE cli_accounts SET state='reconnect' WHERE user_id=?`, e.owner.id); err != nil {
			t.Fatal(err)
		}
		_, _, check, err := e.svc.SignInOn(t.Context(), e.owner.id, node, "claude")
		if err != nil {
			t.Fatal(err)
		}
		return check
	}
	if err := open()(t.Context()); err != nil || e.rowOf(e.owner.id, cliworker.Claude, 1).state != Connected {
		t.Fatalf("an account left as it was: %v, %+v", err, e.rowOf(e.owner.id, cliworker.Claude, 1))
	}
	check := open()
	expect(t, e.owner.do("DELETE", "/api/me/cli-accounts/claude", nil), http.StatusNoContent)
	if err := check(t.Context()); err != nil || e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatalf("the account came back after it was disconnected: %v", err)
	}
}

func TestTheCheckAfterASignInTerminalStopsWithItsContext(t *testing.T) {
	e := newTurnEnv(t)
	e.quiet()
	c, node := e.computer(e.owner.id)
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	c.mu.Lock()
	c.override = func(call nodeCall) (int, string, bool) {
		if strings.HasPrefix(call.path, "/status/") {
			<-held
		}
		return 0, "", false
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.svc.checkSignIn(ctx, e.owner.id, node, "claude", pin{}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a check without an answer said nothing")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the check outlived its context")
	}
}
