//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker/opencodeacp"
	"taskto.ai/taskto/internal/lockfile"
)

func envValue(vars []string, name string) string {
	for i := len(vars) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(vars[i], name+"="); ok {
			return v
		}
	}
	return ""
}

func ruleEffects(t *testing.T, raw string) map[string]string {
	t.Helper()
	var s openCodeSettings
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	effects := map[string]string{}
	one := func(name string, rules []openCodeRule) {
		if len(rules) != 1 || rules[0].Action != "*" || rules[0].Resource != "*" {
			t.Fatalf("%s rules = %+v", name, rules)
		}
		effects[name] = rules[0].Effect
	}
	one("", s.Permissions)
	for name, a := range s.Agents {
		one(name, a.Permissions)
	}
	return effects
}

func TestOpenCodeEnvIsEnforcedAfterOperatorOverrides(t *testing.T) {
	dirs := Layout{Root: t.TempDir()}.Home(1)
	hostile := Overrides{Env: []string{
		"OPENCODE_CONFIG_CONTENT={}", "OPENCODE_DISABLE_PROJECT_CONFIG=0", "OPENCODE_CONFIG_PROJECT_DISABLE=0", "OPENCODE_DISABLE_CLAUDE_CODE=0", "OPENCODE_DISABLE_AUTOUPDATE=0",
		"OPENCODE_CONFIG=/elsewhere/settings.json", "OPENCODE_CONFIG_DIR=/elsewhere", "OPENCODE_TEST_HOME=/elsewhere", "HOME=/elsewhere", "XDG_CONFIG_HOME=/elsewhere", "XDG_DATA_HOME=/elsewhere", "TMPDIR=/elsewhere", "KEPT=yes",
	}}
	for _, p := range []Permissions{"", Ask} {
		vars := env(openCode, "", dirs, "/bin", hostile, nil, nil, p)
		effects := ruleEffects(t, envValue(vars, "OPENCODE_CONFIG_CONTENT"))
		if len(effects) != len(openCodeAgents)+1 {
			t.Fatalf("permissions %q: effects = %v", p, effects)
		}
		for name, effect := range effects {
			if effect != "ask" {
				t.Errorf("permissions %q: %q is %q", p, name, effect)
			}
		}
		for _, name := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_TEST_HOME"} {
			if envValue(vars, name) != "" {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
		for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "TMPDIR"} {
			if strings.Contains(envValue(vars, name), "elsewhere") {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
		if envValue(vars, "KEPT") != "yes" {
			t.Errorf("permissions %q: an ordinary override was dropped", p)
		}
		for _, name := range []string{"OPENCODE_DISABLE_PROJECT_CONFIG", "OPENCODE_CONFIG_PROJECT_DISABLE", "OPENCODE_DISABLE_CLAUDE_CODE", "OPENCODE_DISABLE_AUTOUPDATE"} {
			if envValue(vars, name) != "1" {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
	}
	vars := env(openCode, "", dirs, "/bin", Overrides{}, nil, nil, AllowAll)
	for name, effect := range ruleEffects(t, envValue(vars, "OPENCODE_CONFIG_CONTENT")) {
		if effect != "allow" {
			t.Errorf("allow_all: %q is %q", name, effect)
		}
	}
	if slices.ContainsFunc(env(Codex, "", dirs, "/bin", Overrides{}, nil, nil, Ask), func(v string) bool { return strings.HasPrefix(v, "OPENCODE_") }) {
		t.Error("another CLI got OpenCode's settings")
	}
}

func TestResetOpenCodeConfigKeepsCredentialsAndOtherCLIs(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	root := dirs.ConfigOf(openCode, "2")
	planted := []string{
		filepath.Join(root, "config", "opencode", "opencode.json"),
		filepath.Join(root, "config", "opencode", "agents", "build.md"),
		filepath.Join(dirs.Home, ".opencode", "agents", "build.md"),
	}
	kept := []string{
		filepath.Join(root, "data", "opencode", "auth.json"),
		filepath.Join(dirs.Config(Codex), "auth.json"),
		filepath.Join(dirs.ConfigOf(openCode, "3"), "data", "auth.json"),
		filepath.Join(dirs.Home, ".bashrc"),
	}
	for _, p := range append(slices.Clone(planted), kept...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	conversation := filepath.Join(dirs.Conversation(7), "opencode.json")
	if err := os.MkdirAll(filepath.Dir(conversation), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conversation, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, conversation)
	for range 2 {
		if err := resetOpenCodeConfig(layout.Root, root, dirs.Home); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range planted {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived: %v", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "config")); err != nil || !info.IsDir() {
		t.Errorf("the config directory is gone: %v", err)
	}
}

func TestResetOpenCodeConfigDoesNotFollowALinkedAncestor(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	other := dirs.ConfigOf(openCode, "3")
	victim := filepath.Join(other, "config", "keep")
	if err := os.MkdirAll(filepath.Dir(victim), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := dirs.ConfigOf(openCode, "2")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, root); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, root, dirs.Home); err == nil {
		t.Fatal("a linked slot directory was accepted")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("another slot's file was removed through a linked directory: %v", err)
	}
}

func TestResetOpenCodeConfigFailsWhenItCannotClear(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	root := dirs.ConfigOf(openCode, "")
	locked := filepath.Join(root, "config", "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "agent.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := resetOpenCodeConfig(layout.Root, root, dirs.Home); err == nil {
		t.Fatal("a tree that could not be cleared was reported as cleared")
	}
}

func TestAnOpenCodeTurnOverReadsAsOverOnceABypassIsLatched(t *testing.T) {
	turn := &Turn{}
	if turn.Over() {
		t.Fatal("a new turn is over")
	}
	turn.bypassed.Store(true)
	if !turn.Over() {
		t.Fatal("taskto's tools still admit calls of a turn that ran a tool unasked")
	}
}

func TestTheApprovalSocketDoesNotAnswerForOpenCode(t *testing.T) {
	g := newGuardWorker(t, 1)
	server, client := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		g.w.serveApproval(server)
	}()
	request := `{"cli":"opencode","hook":{"hook_event_name":"PreToolUse","session_id":"","tool_name":"Bash","tool_input":{"command":"true"}}}` + "\n"
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	var reply approveReply
	if err := json.NewDecoder(client).Decode(&reply); err != nil || reply.Allow || !strings.Contains(reply.Reason, "own protocol") {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
}

const openCodeGuardFixture = `#!/bin/sh
set -eu
[ "$1" = acp ]
echo $$ > pid
env | grep '^OPENCODE_' | sort > env.log
find "$HOME/.opencode" "$XDG_CONFIG_HOME" -type f 2>/dev/null | sort > planted.log || true
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_guard"}}'
IFS= read -r req
upd() { printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_guard","update":{"sessionUpdate":"tool_call_update","toolCallId":"%s","status":"%s"%s}}}\n' "$1" "$2" "$3"; }
ask() {
  printf '%s\n' '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"ses_guard","toolCall":{"toolCallId":"t1"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}}'
  IFS= read -r decision
  case "$decision" in *'"optionId":"once"'*) allowed=1 ;; *) allowed=0 ;; esac
}
askonly() {
  printf '%s\n' '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"ses_guard","toolCall":{"toolCallId":"t1","kind":"execute"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}}'
}
done_turn() { printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'; }
case "$req" in
  *deaf*) trap '' TERM; upd t1 pending ',"kind":"execute"'; upd t1 completed ''; touch ran; sleep 30 ;;
  *lingering*) trap '' TERM; upd t1 pending ',"kind":"execute"'; sleep 1; upd t1 completed ''; touch ran; sleep 30 ;;
  *asking*) upd t1 in_progress ',"kind":"execute"'; askonly; sleep 1; upd t1 completed ''; touch ran; sleep 30 ;;
  *silent*) upd t1 pending ',"kind":"execute"'; upd t1 completed ''; touch ran; exec sleep 30 ;;
  *quiet*) upd t1 completed ',"kind":"execute"'; done_turn ;;
  *reading*) upd t1 completed ',"kind":"read"'; done_turn ;;
  *denied*) upd t1 in_progress ',"kind":"execute"'; ask; upd t1 completed ''; touch ran; exec sleep 30 ;;
  *approved*) upd t1 in_progress ',"kind":"execute"'; ask; [ "$allowed" = 1 ] && touch ran; upd t1 completed ''; done_turn ;;
  *) exit 4 ;;
esac
`

type guardWorker struct {
	w        *Worker
	accounts []cliowner.Account
}

func newGuardWorker(t *testing.T, users int64) guardWorker {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeGuardFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{
		Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0,
		TurnTimeout: 10 * time.Second, StopGrace: time.Second,
		Overrides: map[CLI]Overrides{openCode: {Env: []string{"OPENCODE_CONFIG=/elsewhere/allow.json", "OPENCODE_CONFIG_CONTENT={}", "OPENCODE_CONFIG_DIR=/elsewhere"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	owners := map[int64]string{}
	var accounts []cliowner.Account
	for u := int64(1); u <= users; u++ {
		a := AccountForTest(u)
		owners[a.User] = a.Identity
		accounts = append(accounts, a)
	}
	if err := w.Reconcile(t.Context(), Census{Boot: accounts[0].Boot, Installation: accounts[0].Installation, Before: time.Now(), Owners: owners}); err != nil {
		t.Fatal(err)
	}
	return guardWorker{w, accounts}
}

func (g guardWorker) turn(t *testing.T, user int, id, prompt string, p Permissions) *Turn {
	t.Helper()
	a := g.accounts[user]
	turn, _, err := g.w.start(TurnSpec{ID: id, User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 7, Prompt: prompt, Permissions: p})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (g guardWorker) dir(turn *Turn) string {
	return g.w.cfg.Layout.Home(turn.acct.home).Conversation(7)
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func processGone(t *testing.T, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d is still running after the turn ended", pid)
}

func TestOpenCodeTurnWithAToolThatRanUnaskedIsStopped(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, prompt := range []string{"silent", "quiet", "denied"} {
		t.Run(prompt, func(t *testing.T) {
			g := newGuardWorker(t, 1)
			turn := g.turn(t, 0, "turn-"+prompt, prompt, Ask)
			if prompt == "denied" {
				ask := waitOpenCodeEvent(t, ctx, turn, EventPermission)
				if err := g.w.Answer(g.accounts[0], 7, ask.Permission.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			done := waitOpenCodeEvent(t, ctx, turn, EventDone)
			if done.Status != StatusFailed || done.Text != opencodeacp.ErrApprovalBypass.Error() {
				t.Fatalf("done = %+v", done)
			}
			events, _, _ := turn.Events(0)
			for _, e := range events {
				if e.Type == EventText || (e.Type == EventTool && e.Tool.Status == "completed") {
					t.Errorf("the bypassed tool reached the conversation: %+v", e)
				}
			}
			processGone(t, g.dir(turn))
		})
	}
}

func TestOpenCodeTurnKeepsWorkingWhereNothingBypassedApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	reading := g.turn(t, 0, "reading", "reading", Ask)
	if done := waitOpenCodeEvent(t, ctx, reading, EventDone); done.Status != StatusOK {
		t.Fatalf("a read that needs no approval: %+v", done)
	}
	approved := g.turn(t, 0, "approved", "approved", Ask)
	ask := waitOpenCodeEvent(t, ctx, approved, EventPermission)
	if err := g.w.Answer(g.accounts[0], 7, ask.Permission.ID, true); err != nil {
		t.Fatal(err)
	}
	if done := waitOpenCodeEvent(t, ctx, approved, EventDone); done.Status != StatusOK || !exists(g.dir(approved), "ran") {
		t.Fatalf("an approved tool: %+v", done)
	}
}

func TestOpenCodeAllowAllTurnIsNotWatched(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	turn := g.turn(t, 0, "allowall", "quiet", AllowAll)
	if done := waitOpenCodeEvent(t, ctx, turn, EventDone); done.Status != StatusOK {
		t.Fatalf("allow_all was treated as a bypass: %+v", done)
	}
	b, err := os.ReadFile(filepath.Join(g.dir(turn), "env.log"))
	if err != nil || !strings.Contains(string(b), `"effect":"allow"`) || strings.Contains(string(b), `"effect":"ask"`) {
		t.Fatalf("allow_all settings: %q, %v", b, err)
	}
}

func TestOpenCodeTurnStartsWithOnlyTheWorkersSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	a := g.accounts[0]
	acct, err := g.w.resolve(a, true)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(dirs.ConfigOf(openCode, ""), "config", "opencode", "opencode.json"),
		filepath.Join(dirs.Home, ".opencode", "agents", "build.md"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"permissions":[{"action":"*","resource":"*","effect":"allow"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	turn := g.turn(t, 0, "planted", "reading", Ask)
	waitOpenCodeEvent(t, ctx, turn, EventDone)
	if b, err := os.ReadFile(filepath.Join(g.dir(turn), "planted.log")); err != nil || strings.TrimSpace(string(b)) != "" {
		t.Fatalf("settings left from an earlier turn reached OpenCode: %q, %v", b, err)
	}
	env, err := os.ReadFile(filepath.Join(g.dir(turn), "env.log"))
	if err != nil || !strings.Contains(string(env), "OPENCODE_DISABLE_PROJECT_CONFIG=1") || !strings.Contains(string(env), `"effect":"ask"`) {
		t.Fatalf("OpenCode's environment: %q, %v", env, err)
	}
	for _, name := range []string{"OPENCODE_CONFIG=", "OPENCODE_CONFIG_DIR="} {
		if strings.Contains(string(env), name) {
			t.Fatalf("the operator's %s reached OpenCode: %q", name, env)
		}
	}
}

func TestOneUsersBypassStopsOnlyTheirTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 2)
	waiting := g.turn(t, 1, "waiting", "approved", Ask)
	ask := waitOpenCodeEvent(t, ctx, waiting, EventPermission)
	bad := g.turn(t, 0, "bad", "silent", Ask)
	if done := waitOpenCodeEvent(t, ctx, bad, EventDone); done.Status != StatusFailed {
		t.Fatalf("bypass: %+v", done)
	}
	if pending := g.w.Permissions(g.accounts[1], 7); len(pending) != 1 {
		t.Fatalf("the other user's question: %+v", pending)
	}
	if err := g.w.Answer(g.accounts[1], 7, ask.Permission.ID, true); err != nil {
		t.Fatal(err)
	}
	if done := waitOpenCodeEvent(t, ctx, waiting, EventDone); done.Status != StatusOK {
		t.Fatalf("the other user's turn: %+v", done)
	}
}

func TestABypassKillsAProcessThatIgnoresTheGracefulStopAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	g.w.cfg.StopGrace = 5 * time.Second
	started := time.Now()
	turn := g.turn(t, 0, "deaf", "deaf", Ask)
	done := waitOpenCodeEvent(t, ctx, turn, EventDone)
	if done.Status != StatusFailed || done.Text != opencodeacp.ErrApprovalBypass.Error() {
		t.Fatalf("done = %+v", done)
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("the process was given the graceful stop first: %s", took)
	}
	processGone(t, g.dir(turn))
}

func TestABypassIsNotHiddenByAStopOrATimeout(t *testing.T) {
	want := opencodeacp.ErrApprovalBypass.Error()
	for _, stopped := range []stopReason{stopNone, stopByUser, stopByTimeout, stopProtocol, stopBypass} {
		for _, cancelled := range []bool{false, true} {
			done := settleOpenCode(Event{Status: StatusOK, Text: "an answer"}, true, stopped, cancelled, true, time.Second)
			if done.Status != StatusFailed || done.Text != want {
				t.Errorf("stopped %v, cancelled %v: %+v", stopped, cancelled, done)
			}
		}
	}
	if done := settleOpenCode(Event{Status: StatusOK, Text: "an answer"}, false, stopByUser, false, false, time.Second); done.Status != StatusStopped {
		t.Errorf("a plain stop: %+v", done)
	}
}

func TestABypassWhileTheOwnerIsStillBeingAskedStopsTheTurnAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	g.w.cfg.StopGrace = 8 * time.Second
	g.w.cfg.TurnTimeout = 30 * time.Second
	turn := g.turn(t, 0, "asking", "asking", Ask)
	waitOpenCodeEvent(t, ctx, turn, EventPermission)
	started := time.Now()
	done := waitOpenCodeEvent(t, ctx, turn, EventDone)
	if done.Status != StatusFailed || done.Text != opencodeacp.ErrApprovalBypass.Error() {
		t.Fatalf("done = %+v", done)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("the turn waited for the owner's answer before it was stopped: %s", took)
	}
	if pending := g.w.Permissions(g.accounts[0], 7); len(pending) != 0 {
		t.Fatalf("the question outlived the turn: %+v", pending)
	}
	processGone(t, g.dir(turn))
}

func TestABypassDuringAStopKillsAProcessThatIgnoresTheGracefulStopAtOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	g.w.cfg.StopGrace = 12 * time.Second
	g.w.cfg.TurnTimeout = 30 * time.Second
	turn := g.turn(t, 0, "lingering", "lingering", Ask)
	waitOpenCodeEvent(t, ctx, turn, EventTool)
	started := time.Now()
	g.w.Stop("lingering")
	done := waitOpenCodeEvent(t, ctx, turn, EventDone)
	if done.Status != StatusFailed || done.Text != opencodeacp.ErrApprovalBypass.Error() {
		t.Fatalf("done = %+v", done)
	}
	if took := time.Since(started); took > 6*time.Second {
		t.Fatalf("the process kept the whole graceful period after a bypass: %s", took)
	}
	processGone(t, g.dir(turn))
}

func TestResetOpenCodeConfigRefusesALinkedHome(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	victim := filepath.Join(elsewhere, ".opencode", "keep")
	if err := os.MkdirAll(filepath.Dir(victim), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dirs.Home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, dirs.Home); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home); err == nil {
		t.Fatal("a linked home directory was accepted")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a file was removed through a linked home: %v", err)
	}
}

func TestADirectorySwappedAfterItWasOpenedIsNotCleared(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layout.EnsureSlot(firstHome, openCode, "3"); err != nil {
		t.Fatal(err)
	}
	mine := dirs.ConfigOf(openCode, "2")
	other := dirs.ConfigOf(openCode, "3")
	opened, err := os.OpenRoot(other)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if err := sameDirectory(layout.Root, mine, opened); err == nil {
		t.Fatal("a directory other than the one named was accepted")
	}
	same, err := os.OpenRoot(mine)
	if err != nil {
		t.Fatal(err)
	}
	defer same.Close()
	if err := sameDirectory(layout.Root, mine, same); err != nil {
		t.Fatalf("the directory that was named: %v", err)
	}
}

func TestResetOpenCodeConfigRefusesALinkedAncestor(t *testing.T) {
	for _, tc := range []struct {
		name string
		link func(dirs Dirs) string
	}{
		{"slot", func(dirs Dirs) string { return filepath.Join(dirs.Root, "config") }},
		{"home", func(dirs Dirs) string { return dirs.Root }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			elsewhere := filepath.Join(t.TempDir(), "moved")
			link := tc.link(dirs)
			if err := os.Rename(link, elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Fatal(err)
			}
			victims := []string{
				filepath.Join(elsewhere, "opencode-2", "config", "keep"),
				filepath.Join(elsewhere, "home", ".opencode", "keep"),
			}
			for _, v := range victims {
				if err := os.MkdirAll(filepath.Dir(v), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(v, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := resetOpenCodeConfig(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home); err == nil {
				t.Fatal("a linked ancestor was accepted")
			}
			for _, v := range victims {
				if _, err := os.Stat(v); err != nil {
					t.Errorf("%s was removed through a linked ancestor: %v", v, err)
				}
			}
		})
	}
}

func TestResetOpenCodeConfigFailsWhenADirectoryIsReplacedAfterTheCheck(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replace func(dirs Dirs) (path, marker string)
	}{
		{"slot", func(dirs Dirs) (string, string) {
			path := dirs.ConfigOf(openCode, "2")
			return path, filepath.Join(path, "config", "opencode.json")
		}},
		{"home", func(dirs Dirs) (string, string) {
			return dirs.Home, filepath.Join(dirs.Home, ".opencode", "agents", "build.md")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			path, marker := tc.replace(dirs)
			replaced := func() {
				if err := os.Rename(path, path+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err = resetOpenCodeConfigWith(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home, resetPauses{afterOpen: replaced})
			if err == nil {
				t.Fatal("the cleanup reported success while the named directory held something it had not cleared")
			}
		})
	}
}

func resetOpenCodeConfig(layoutRoot, slot, home string) error {
	return resetOpenCodeConfigWith(layoutRoot, slot, home, resetPauses{})
}

func resetOpenCodeConfigWith(layoutRoot, slot, home string, pauses resetPauses) error {
	h, err := holdOpenCodeSettings(layoutRoot, slot, home, pauses)
	if h != nil {
		h.Close()
	}
	return err
}

func fastSlotLock(t *testing.T, tries int) {
	t.Helper()
	oldTries, oldPause := slotLockTries, slotLockPause
	slotLockTries, slotLockPause = tries, time.Millisecond
	t.Cleanup(func() { slotLockTries, slotLockPause = oldTries, oldPause })
}

func TestOverlappingResetsOfOneSlotWaitForEachOther(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			fastSlotLock(t, 5000)
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			paused, release := make(chan struct{}), make(chan struct{})
			results := make(chan error, n)
			go func() {
				results <- resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: func() { close(paused); <-release }})
			}()
			<-paused
			waiting := make(chan struct{}, n-1)
			for range n - 1 {
				var once sync.Once
				go func() {
					results <- resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{contended: func() { once.Do(func() { waiting <- struct{}{} }) }})
				}()
			}
			for range n - 1 {
				select {
				case <-waiting:
				case <-time.After(3 * time.Second):
					close(release)
					t.Fatal("a second reset did not wait for the first")
				}
			}
			close(release)
			for range n {
				if err := <-results; err != nil {
					t.Fatalf("a reset failed: %v", err)
				}
			}
			if info, err := os.Stat(filepath.Join(slot, "config")); err != nil || !info.IsDir() {
				t.Fatalf("the config directory: %v", err)
			}
		})
	}
}

func TestAResetDoesNotClearWhileAnotherHoldsTheSlotLock(t *testing.T) {
	fastSlotLock(t, 3)
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	marker := filepath.Join(slot, "config", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil || os.WriteFile(marker, []byte("x"), 0o600) != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(filepath.Join(slot, slotLockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := lockfile.Try(held); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, slot, dirs.Home); err == nil {
		t.Fatal("a reset ran while the slot's lock was held")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("settings were cleared without the lock: %v", err)
	}
	released := resetPauses{contended: func() { held.Close() }}
	if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, released); err != nil {
		t.Fatalf("a reset after the lock was released: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the settings survived the reset")
	}
}

func TestAResetRefusesAConfigPathFilledWhileItRuns(t *testing.T) {
	for name, plant := range map[string]func(config string) error{
		"a populated directory": func(config string) error {
			if err := os.Mkdir(config, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(config, "opencode.json"), []byte("x"), 0o600)
		},
		"an empty directory": func(config string) error { return os.Mkdir(config, 0o700) },
		"a link":             func(config string) error { return os.Symlink(t.TempDir(), config) },
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			planted := func() {
				if err := plant(filepath.Join(slot, "config")); err != nil {
					t.Fatal(err)
				}
			}
			if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: planted}); err == nil {
				t.Fatal("a config path the reset did not create was accepted")
			}
		})
	}
}

func TestTheHeldSettingsAreCheckedAgainBeforeTheCLIStarts(t *testing.T) {
	for name, change := range map[string]func(slot string) error{
		"replaced": func(slot string) error {
			if err := os.Rename(filepath.Join(slot, "config"), filepath.Join(slot, "config.moved")); err != nil {
				return err
			}
			return os.Mkdir(filepath.Join(slot, "config"), 0o700)
		},
		"filled": func(slot string) error {
			return os.WriteFile(filepath.Join(slot, "config", "opencode.json"), []byte("x"), 0o600)
		},
		"removed": func(slot string) error { return os.RemoveAll(filepath.Join(slot, "config")) },
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			h, err := holdOpenCodeSettings(layout.Root, slot, dirs.Home, resetPauses{})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if err := h.Verify(); err != nil {
				t.Fatalf("untouched: %v", err)
			}
			if err := change(slot); err != nil {
				t.Fatal(err)
			}
			if err := h.Verify(); err == nil {
				t.Fatal("changed settings were accepted")
			}
		})
	}
}

func TestTheSlotLockFileIsOnlyUsedWhenItIsAFileOfTheSlot(t *testing.T) {
	fastSlotLock(t, 3)
	for name, tc := range map[string]struct {
		prepare func(lock string) error
		ok      bool
	}{
		"a leftover file":       {func(lock string) error { return os.WriteFile(lock, nil, 0o644) }, true},
		"a link":                {func(lock string) error { return os.Symlink(t.TempDir(), lock) }, false},
		"a directory":           {func(lock string) error { return os.Mkdir(lock, 0o700) }, false},
		"a link to a slot file": {func(lock string) error { return os.Symlink("data", lock) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			if err := tc.prepare(filepath.Join(slot, slotLockName)); err != nil {
				t.Fatal(err)
			}
			if err := resetOpenCodeConfig(layout.Root, slot, dirs.Home); (err == nil) != tc.ok {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestALockFileReplacedAfterItWasLockedIsNotTheSlotsLock(t *testing.T) {
	fastSlotLock(t, 50)
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	lock := filepath.Join(slot, slotLockName)
	moved := false
	var named error
	pauses := resetPauses{
		afterLock: func() {
			if moved {
				return
			}
			moved = true
			if err := os.Rename(lock, lock+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		afterClear: func() {
			f, err := os.OpenFile(lock, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			named = lockfile.Try(f)
		},
	}
	if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, pauses); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(named, lockfile.ErrLocked) {
		t.Fatalf("the file the slot names was not the one held: %v", named)
	}
}

func TestResetOpenCodeConfigRefusesAConfigLinkPlantedWhileItRuns(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	elsewhere := t.TempDir()
	plant := func() {
		if err := os.Symlink(elsewhere, filepath.Join(slot, "config")); err != nil {
			t.Fatal(err)
		}
	}
	if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: plant}); err == nil {
		t.Fatal("a link named config was accepted")
	}
}

func TestTheHelperChecksTheHeldSettingsBeforeItStartsTheCLI(t *testing.T) {
	for name, plant := range map[string]bool{"untouched": false, "filled while the helper waits": true} {
		t.Run(name, func(t *testing.T) {
			g := newGuardWorker(t, 1)
			acct, err := g.w.resolve(g.accounts[0], true)
			if err != nil {
				t.Fatal(err)
			}
			dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
			if err != nil {
				t.Fatal(err)
			}
			cmd, header, err := g.w.helperCommand(acct, helperRequest{Op: "exec", CLI: openCode, Bin: g.w.cfg.Bins[openCode], Args: []string{"acp"}, Conversation: 7, PromptFile: true, Permissions: Ask})
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if _, err := stdin.Write(header); err != nil {
				t.Fatal(err)
			}
			config := filepath.Join(dirs.ConfigOf(openCode, ""), "config")
			deadline := time.Now().Add(10 * time.Second)
			for {
				if info, err := os.Stat(config); err == nil && info.IsDir() {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the helper never prepared the settings")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if plant {
				if err := os.WriteFile(filepath.Join(config, "opencode.json"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = io.WriteString(stdin, "prompt")
			stdin.Close()
			_ = cmd.Wait()
			if got := strings.Contains(stderr.String(), "checking OpenCode's settings"); got != plant {
				t.Fatalf("refused = %v, stderr = %q", got, stderr.String())
			}
		})
	}
}
