//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

const openCodeTurnBranch = `"acp")
  IFS= read -r req
  printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
  IFS= read -r req
  if [ -e "@DIR@/authfail" ]; then
    printf '%s\n' '{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"auth"}}'
    exit 0
  fi
  printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_turn"}}'
  IFS= read -r req
  echo "$req" >> "@DIR@/prompts"
  case "$req" in
  *'"text":"ask'*)
    printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_turn","update":{"sessionUpdate":"tool_call","toolCallId":"tool1","title":"Run a tool","kind":"execute","rawInput":{"command":"pwd"}}}}'
    printf '%s\n' '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"ses_turn","toolCall":{"toolCallId":"tool1","kind":"execute"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}}'
    IFS= read -r decision
    ;;
  esac
  printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_turn","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}}}'
  printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn","usage":{"inputTokens":6,"outputTokens":2}}}'
  ;;
`

type openCodeTurns struct {
	*turnEnv
	dir string
}

func newOpenCodeTurnEnv(t *testing.T) openCodeTurns {
	t.Helper()
	dir := t.TempDir()
	script := strings.Replace(openCodeScript, "case \"$*\" in\n", "case \"$*\" in\n"+openCodeTurnBranch, 1)
	bin := filepath.Join(dir, "opencode")
	if err := os.WriteFile(bin, []byte(strings.ReplaceAll(script, "@DIR@", dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newTurnEnvWith(t, func(cfg *cliworker.Config) { cfg.Bins[cliworker.OpenCode] = bin })
	expect(t, e.owner.importKey("opencode", keyGood), http.StatusOK)
	return openCodeTurns{turnEnv: e, dir: dir}
}

func (o openCodeTurns) prompts() int {
	raw, err := os.ReadFile(filepath.Join(o.dir, "prompts"))
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "\n")
}

func (o openCodeTurns) state(c *client, conversation int64) string {
	o.t.Helper()
	code, _, body := o.post(conversation, "/cli/wait", map[string]string{"cli": "opencode"})
	if code != http.StatusOK {
		o.t.Fatalf("/cli/wait = %d %s", code, body)
	}
	switch {
	case strings.Contains(body, `"connected"`):
		return "connected"
	case strings.Contains(body, `"disconnected"`):
		return "disconnected"
	}
	return body
}

func TestAnOpenCodeTurnRunsOnTheOwnersAccountAndNoOthers(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.owner)
	events := o.turn(conv, turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK || d.Text != "hi" {
		t.Fatalf("done = %+v", d)
	}
	if s := o.sessionOf(conv, "opencode"); s != "ses_turn" {
		t.Fatalf("session = %q", s)
	}
	if o.prompts() != 1 {
		t.Fatalf("prompts = %d", o.prompts())
	}
	theirs := o.conversation(o.other)
	events = o.turn(theirs, turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK || d.Text != "hi" {
		t.Fatalf("a user with no OpenCode account runs on its free models: %+v", d)
	}
	if o.prompts() != 2 {
		t.Fatalf("prompts = %d", o.prompts())
	}
	var slot int
	var method, state string
	if err := o.db.QueryRow(`SELECT slot, auth_method, state FROM cli_accounts WHERE user_id = ? AND cli = 'opencode'`, o.other.id).Scan(&slot, &method, &state); err != nil {
		t.Fatal(err)
	}
	if slot != 1 || method != openCodeFreeMethod || state != "connected" {
		t.Fatalf("the free account = slot %d, %q, %q", slot, method, state)
	}
	var n int
	if err := o.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action = ? AND actor_id = ?`, audit.CLIAccountConnected, o.other.id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("connected events for the free account = %d, %v; want 1", n, err)
	}
	if got := o.state(o.owner, conv); got != "connected" {
		t.Fatalf("the owner's wait: %s", got)
	}
	if got := o.state(o.other, theirs); got != "connected" {
		t.Fatalf("another user's wait: %s", got)
	}
	events = o.turn(theirs, turnBody{Turn: "t2", CLI: "opencode", Model: "default", Prompt: "again"})
	if d := done(events); d.Status != cliworker.StatusOK || o.prompts() != 3 {
		t.Fatalf("a second free turn: %+v", d)
	}
	if err := o.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE user_id = ? AND cli = 'opencode'`, o.other.id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("free accounts after two turns = %d, %v", n, err)
	}
}

func TestAnOpenCodeTurnAsksTheOwnerAndAllowAllIsPerConversation(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	ctx := context.Background()
	conv := o.conversation(o.owner)
	res := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := o.post(conv, "/cli/turn", turnBody{Turn: "ask", CLI: "opencode", Model: "default", Prompt: "ask now"})
		res <- events
	}()
	var q cliworker.PermissionRequest
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		qs, err := o.svc.Questions(ctx, o.owner.id, conv)
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) == 1 {
			q = qs[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no question came")
		}
	}
	if qs, _ := o.svc.Questions(ctx, o.other.id, conv); len(qs) != 0 {
		t.Fatalf("another user sees %+v", qs)
	}
	if err := o.svc.Answer(ctx, o.other.id, conv, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("another user's answer: %v", err)
	}
	if qs, _ := o.svc.Questions(ctx, o.owner.id, conv); len(qs) != 1 {
		t.Fatalf("the refused answer left the question: %+v", qs)
	}
	if err := o.svc.Answer(ctx, o.owner.id, conv, q.ID, true); err != nil {
		t.Fatal(err)
	}
	if d := done(<-res); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}

	free := o.conversation(o.owner)
	if _, err := o.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, free); err != nil {
		t.Fatal(err)
	}
	events := o.turn(free, turnBody{Turn: "free", CLI: "opencode", Model: "default", Prompt: "ask now"})
	for _, ev := range events {
		if ev.Type == cliworker.EventPermission {
			t.Fatalf("an allow_all conversation asked: %+v", ev)
		}
	}
	again := o.conversation(o.owner)
	go func() {
		_, events, _ := o.post(again, "/cli/turn", turnBody{Turn: "ask", CLI: "opencode", Model: "default", Prompt: "ask now"})
		res <- events
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if qs, _ := o.svc.Questions(ctx, o.owner.id, again); len(qs) == 1 {
			if err := o.svc.Answer(ctx, o.owner.id, again, qs[0].ID, false); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("another conversation of the owner did not ask")
		}
	}
	<-res
}

func TestAnOpenCodeTurnRefusals(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.owner)
	if code, _, _ := o.post(conv, "/cli/turn", turnBody{Turn: "t", CLI: "opencode", Model: "opus", Prompt: "x"}); code != http.StatusBadRequest {
		t.Fatalf("a model OpenCode doesn't offer: %d", code)
	}
	code, events, _ := o.post(conv, "/cli/turn", turnBody{Turn: "t", CLI: "opencode", Model: "default", Prompt: "x", Replay: true})
	if code != http.StatusOK || done(events).Status != cliworker.StatusFailed || !strings.Contains(done(events).Text, "never sent again") {
		t.Fatalf("a replay of a lost OpenCode turn: %d %+v", code, events)
	}
	if o.prompts() != 0 {
		t.Fatalf("a lost turn's prompt was sent again: %d", o.prompts())
	}
	events = o.turn(conv, turnBody{Turn: "t", CLI: "opencode", Model: "default", Prompt: "x"})
	if done(events).Status != cliworker.StatusOK || o.prompts() != 1 {
		t.Fatalf("the turn: %+v", done(events))
	}
	code, events, _ = o.post(conv, "/cli/turn", turnBody{Turn: "t", CLI: "opencode", Model: "default", Prompt: "x", Replay: true})
	if code != http.StatusOK || done(events).Status != cliworker.StatusOK || o.prompts() != 1 {
		t.Fatalf("a turn the worker still has must be reattached, not refused or run again: %d prompts=%d %+v", code, o.prompts(), events)
	}
}

func TestOpenCodeIsOfferedOnlyToThoseWhoCanRunIt(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	listed := false
	for _, p := range o.svc.Providers() {
		listed = listed || p.CLI == string(cliworker.OpenCode) && len(p.Models) == 1 && p.Models[0].ID == "default"
	}
	if !listed {
		t.Fatal("OpenCode is not a model provider with its binary")
	}
	if !o.runnable(o.owner, cliworker.OpenCode) {
		t.Fatal("a connected OpenCode account can't run OpenCode")
	}
	if !o.runnable(o.other, cliworker.OpenCode) {
		t.Fatal("a member with no OpenCode account can't run OpenCode's free models")
	}
	var rows int
	if err := o.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE user_id = ?`, o.other.id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("offering OpenCode wrote %d account rows, %v", rows, err)
	}
	expect(t, o.other.importKey("opencode", keyGood), http.StatusOK)
	if !o.runnable(o.other, cliworker.OpenCode) {
		t.Fatal("a member with a connected OpenCode account can't run OpenCode")
	}
	o.setMode(o.other, "shared")
	if o.runnable(o.other, cliworker.OpenCode) {
		t.Fatal("a member in shared-only mode can run OpenCode")
	}
	bare := newEnv(t, LocalUnsafe, nil)
	for _, p := range bare.svc.Providers() {
		if p.CLI == string(cliworker.OpenCode) {
			t.Fatalf("OpenCode is offered with no binary: %+v", p)
		}
	}
}

func TestAnOpenCodeTurnNeverSwitchesToAnotherEngine(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	o.owner.connect(cliworker.Claude)
	o.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}}})
	if err := os.WriteFile(filepath.Join(o.dir, "authfail"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	conv := o.conversation(o.owner)
	events := o.turn(conv, turnBody{Turn: "t", CLI: "opencode", Model: "default", Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusLoginRequired {
		t.Fatalf("done = %+v", d)
	}
	if calls := clitest.Calls(t, o.dirs(o.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("an OpenCode turn that stopped switched to Claude: %+v", calls)
	}
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && strings.Contains(ev.Text, "Claude") {
			t.Fatalf("a switch notice: %+v", ev)
		}
	}
}

func TestAnOpenCodeAccountDisconnectedBeforeTheWorkerStartsRunsNothing(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.owner)
	row, found, err := o.svc.load(context.Background(), o.owner.id, ref{cli: cliworker.OpenCode})
	if err != nil || !found {
		t.Fatalf("the connected row: %v %v", found, err)
	}
	expect(t, o.owner.do(http.MethodDelete, base+"/opencode", nil), http.StatusNoContent)
	p, err := conversations.PrincipalOf(context.Background(), o.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.svc.start(context.Background(), p, turnRequest{Turn: "t", CLI: cliworker.OpenCode, Model: "default", Prompt: "x"}, "c1-t", choice{row: row}, ""); err == nil {
		t.Fatal("a turn started on an account that was disconnected after it was chosen")
	}
	if o.prompts() != 0 {
		t.Fatalf("a prompt reached OpenCode: %d", o.prompts())
	}
}

func TestAnOpenCodeAccountDisconnectedWhileTheTurnIsBeingPreparedRunsNothing(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.owner)
	account := ref{cli: cliworker.OpenCode}
	row, found, err := o.svc.load(context.Background(), o.owner.id, account)
	if err != nil || !found {
		t.Fatalf("the connected row: %v %v", found, err)
	}
	p, err := conversations.PrincipalOf(context.Background(), o.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	unlock := o.svc.lockAccount(watchKey{o.owner.id, account})
	started := make(chan error, 1)
	go func() {
		_, err := o.svc.start(context.Background(), p, turnRequest{Turn: "t", CLI: cliworker.OpenCode, Model: "default", Prompt: "x"}, "c1-t", choice{row: row}, "")
		started <- err
	}()
	select {
	case err := <-started:
		unlock()
		t.Fatalf("a turn was started while a disconnect held the account: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := o.svc.worker.removeOpenCodeSlot(context.Background(), o.owner.id, account.slot); err != nil {
		t.Fatal(err)
	}
	if err := o.svc.deleteOpenCodeRow(context.Background(), o.owner.id, account, true); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-started; err == nil {
		t.Fatal("a turn started on an account whose disconnect finished while it was being prepared")
	}
	if o.prompts() != 0 {
		t.Fatalf("a prompt reached OpenCode: %d", o.prompts())
	}
}

func TestAnOpenCodeAccountDisconnectedAndConnectedAgainWhileTheTurnIsBeingPreparedRunsNothing(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.owner)
	account := ref{cli: cliworker.OpenCode}
	row, found, err := o.svc.load(context.Background(), o.owner.id, account)
	if err != nil || !found {
		t.Fatalf("the connected row: %v %v", found, err)
	}
	p, err := conversations.PrincipalOf(context.Background(), o.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	unlock := o.svc.lockAccount(watchKey{o.owner.id, account})
	started := make(chan error, 1)
	go func() {
		_, err := o.svc.start(context.Background(), p, turnRequest{Turn: "t", CLI: cliworker.OpenCode, Model: "default", Prompt: "x"}, "c1-t", choice{row: row}, "")
		started <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := o.svc.worker.removeOpenCodeSlot(context.Background(), o.owner.id, account.slot); err != nil {
		unlock()
		t.Fatal(err)
	}
	if err := o.svc.deleteOpenCodeRow(context.Background(), o.owner.id, account, true); err != nil {
		unlock()
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := o.svc.markOpenCodeConnected(context.Background(), o.owner.id, account, true); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	if err := <-started; err == nil {
		t.Fatal("a turn prepared for a connection that was removed started on the account connected in its place")
	}
	if o.prompts() != 0 {
		t.Fatalf("a prompt reached OpenCode: %d", o.prompts())
	}
}

func TestOpenCodeIsNoSharedAccountAndNoGenericLogin(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	rec := o.owner.do(http.MethodPost, sharedPath(o.ws), map[string]string{"cli": "opencode", "label": "Company", "base_url": "https://example.com", "api_key": sharedKey})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a shared OpenCode account: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range []string{base + "/opencode/login", base + "/opencode/login/code", base + "/opencode/logout"} {
		if rec := o.owner.do(http.MethodPost, p, map[string]string{"code": "x"}); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	if _, found, _ := o.svc.load(context.Background(), o.owner.id, ref{cli: cliworker.OpenCode}); !found {
		t.Fatal("a generic route removed the OpenCode account")
	}
}

func TestACheckKeepsAFreeOpenCodeAccountConnectedAndAKeyReplacesIt(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	theirs := o.conversation(o.other)
	if d := done(o.turn(theirs, turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("free turn: %+v", d)
	}
	method := func() (m, s string) {
		if err := o.db.QueryRow(`SELECT auth_method, state FROM cli_accounts WHERE user_id = ? AND cli = 'opencode'`, o.other.id).Scan(&m, &s); err != nil {
			t.Fatal(err)
		}
		return m, s
	}
	expect(t, o.other.do(http.MethodPost, base+"/opencode/check", nil), http.StatusOK)
	if m, s := method(); m != openCodeFreeMethod || s != "connected" {
		t.Fatalf("after a check: %q %q; want the free account still connected", m, s)
	}
	expect(t, o.other.importKey("opencode", keyGood), http.StatusOK)
	if m, s := method(); m != openCodeMethod || s != "connected" {
		t.Fatalf("after importing a key: %q %q", m, s)
	}
}
