//go:build unix

package cliworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const openCodeWatchFixture = `#!/bin/sh
set -eu
[ "$1" = acp ]
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_fixture"}}'
IFS= read -r req
update() { printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fixture","update":{"sessionUpdate":"%s","toolCallId":"tool1","status":"%s"%s}}}\n' "$1" "$2" "$3"; }
call() { update tool_call pending ',"title":"Run a tool","kind":"'"$1"'","rawInput":{"command":"pwd"}'; }
finish() { update tool_call_update completed ''; }
end() { printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'; }
stubborn() { trap '' TERM; (trap '' TERM; exec sleep 300) & echo $! > child.pid; echo $$ > leader.pid; }
case "$req" in
  *'"text":"unasked"'*) call execute; finish; end ;;
  *'"text":"read"'*) call read; finish; end ;;
  *'"text":"stubborn"'*) stubborn; call execute; finish; while :; do sleep 1; done ;;
  *'"text":"grace"'*) stubborn; call execute; : > ready; cat > /dev/null; finish; while :; do sleep 1; done ;;
  *'"text":"asked"'*)
    call execute
    printf '%s\n' '{"jsonrpc":"2.0","id":5,"method":"session/request_permission","params":{"sessionId":"ses_fixture","toolCall":{"toolCallId":"tool1","kind":"execute"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}}'
    IFS= read -r decision
    case "$decision" in *'"optionId":"once"'*) sleep 0.3; finish ;; esac
    end ;;
  *) exit 4 ;;
esac
`

type watchRig struct {
	w *Worker
	a cliowner.Account
	b cliowner.Account
}

func newWatchRig(t *testing.T, turnTimeout, grace time.Duration) watchRig {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeWatchFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0, TurnTimeout: turnTimeout, StopGrace: grace})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a, b := AccountForTest(1), AccountForTest(2)
	owners := map[int64]string{a.User: a.Identity, b.User: b.Identity}
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: owners}); err != nil {
		t.Fatal(err)
	}
	return watchRig{w, a, b}
}

func (r watchRig) start(t *testing.T, who cliowner.Account, id, prompt string, perms Permissions) *Turn {
	t.Helper()
	turn, _, err := r.w.start(TurnSpec{ID: id, User: who.User, Identity: who.Identity, Boot: who.Boot, Installation: who.Installation, CLI: openCode, Conversation: 7, Prompt: prompt, Permissions: perms})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (r watchRig) dir(turn *Turn) string {
	return r.w.cfg.Layout.Home(turn.acct.home).Conversation(7)
}

func finalEvent(t *testing.T, turn *Turn) Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	return waitOpenCodeEvent(t, ctx, turn, EventDone)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	waitFor(t, path, func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	})
	return pid
}

func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func TestABypassKillsAProcessThatIgnoresTermAtOnce(t *testing.T) {
	r := newWatchRig(t, time.Minute, 30*time.Second)
	turn := r.start(t, r.a, "bypass", "stubborn", Ask)
	began := time.Now()
	done := finalEvent(t, turn)
	if done.Status != StatusFailed || done.Text != openCodeStoppedText {
		t.Fatalf("result = %+v", done)
	}
	if time.Since(began) > 10*time.Second {
		t.Fatalf("the turn waited out the grace period: %v", time.Since(began))
	}
	events, _, _ := turn.Events(0)
	for _, e := range events {
		if e.Type == EventTool && e.Tool != nil && e.Tool.Status == "completed" {
			t.Fatalf("the bypassing completion was shown: %+v", e)
		}
	}
	for _, name := range []string{"leader.pid", "child.pid"} {
		pid := readPID(t, filepath.Join(r.dir(turn), name))
		waitFor(t, name+" to be gone", func() bool { return gone(pid) })
	}
}

func TestABypassDuringAStopsGraceKillsAtOnceAndKeepsItsText(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		stop    bool
	}{{"user stop", time.Minute, true}, {"timeout", 1500 * time.Millisecond, false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWatchRig(t, tc.timeout, 30*time.Second)
			turn := r.start(t, r.a, "grace", "grace", Ask)
			waitFor(t, "the fixture to be running", func() bool {
				_, err := os.Stat(filepath.Join(r.dir(turn), "ready"))
				return err == nil
			})
			began := time.Now()
			if tc.stop {
				r.w.StopTurnOf(r.a, "grace")
			}
			done := finalEvent(t, turn)
			if done.Status != StatusFailed || done.Text != openCodeStoppedText {
				t.Fatalf("result = %+v", done)
			}
			if time.Since(began) > 10*time.Second {
				t.Fatalf("the turn waited out the grace period: %v", time.Since(began))
			}
			pid := readPID(t, filepath.Join(r.dir(turn), "child.pid"))
			waitFor(t, "the descendant to be gone", func() bool { return gone(pid) })
		})
	}
}

func TestOneUsersBypassStopsOnlyTheirTurn(t *testing.T) {
	r := newWatchRig(t, time.Minute, 30*time.Second)
	other := r.start(t, r.b, "other", "asked", Ask)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ask := waitOpenCodeEvent(t, ctx, other, EventPermission)
	mine := r.start(t, r.a, "mine", "stubborn", Ask)
	if done := finalEvent(t, mine); done.Text != openCodeStoppedText {
		t.Fatalf("bypassing turn: %+v", done)
	}
	if other.Over() || len(r.w.Permissions(r.b, 7)) != 1 {
		t.Fatal("another user's turn was stopped or lost its question")
	}
	if err := r.w.Answer(r.b, 7, ask.Permission.ID, true); err != nil {
		t.Fatal(err)
	}
	if done := finalEvent(t, other); done.Status != StatusOK {
		t.Fatalf("other user's turn: %+v", done)
	}
}

func TestEveryPermissionModeIsCheckedExceptAllowAll(t *testing.T) {
	r := newWatchRig(t, time.Minute, 30*time.Second)
	for _, tc := range []struct {
		perms  Permissions
		prompt string
		status Status
	}{
		{"", "unasked", StatusFailed}, {Ask, "unasked", StatusFailed}, {AllowAll, "unasked", StatusOK},
		{Ask, "read", StatusOK},
	} {
		turn := r.start(t, r.a, "t-"+string(tc.perms)+tc.prompt, tc.prompt, tc.perms)
		if done := finalEvent(t, turn); done.Status != tc.status || (tc.status == StatusFailed && done.Text != openCodeStoppedText) {
			t.Fatalf("mode %q, %s: %+v", tc.perms, tc.prompt, done)
		}
	}
}

func TestABypassRevokesTheTurnBeforeItEnds(t *testing.T) {
	turn := &Turn{}
	if turn.Over() {
		t.Fatal("a new turn is over")
	}
	turn.revoke()
	if !turn.Over() || turn.done {
		t.Fatalf("revoked turn: over %v, done %v", turn.Over(), turn.done)
	}
}

func TestAnUnapprovedCompletionRevokesTheTurnThatRanIt(t *testing.T) {
	r := newWatchRig(t, time.Minute, 30*time.Second)
	for _, tc := range []struct {
		prompt  string
		revoked bool
	}{{"unasked", true}, {"read", false}} {
		turn := r.start(t, r.a, "revoked-"+tc.prompt, tc.prompt, Ask)
		finalEvent(t, turn)
		turn.mu.Lock()
		revoked := turn.revoked
		turn.mu.Unlock()
		if revoked != tc.revoked {
			t.Fatalf("%s: revoked = %v, want %v", tc.prompt, revoked, tc.revoked)
		}
	}
}
