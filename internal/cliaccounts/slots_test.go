//go:build unix

package cliaccounts

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func TestParseHandle(t *testing.T) {
	for in, want := range map[string]ref{
		"claude":   {cli: cliworker.Claude},
		"codex-2":  {cli: cliworker.Codex, slot: "2"},
		"grok-9":   {cli: cliworker.Grok, slot: "9"},
		"claude-1": {}, "claude-10": {}, "claude-s3": {}, "claude-": {}, "foo": {}, "foo-2": {}, "": {}, "claude-2-2": {},
	} {
		got, ok := parseHandle(in)
		if ok != (want != ref{}) || got != want {
			t.Errorf("parseHandle(%q) = %+v %v", in, got, ok)
		}
		if ok && got.handle() != in {
			t.Errorf("handle of %q = %q", in, got.handle())
		}
	}
}

func TestSeveralAccountsPerCLI(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")

	owner.connect(cliworker.Claude)
	owner.connectAccount("claude-2")
	ids := []string{}
	for _, a := range owner.list().Accounts {
		ids = append(ids, a.ID)
	}
	if strings.Join(ids, " ") != "claude claude-2 codex grok" {
		t.Fatalf("accounts = %v", ids)
	}
	second := owner.accountByID("claude-2")
	if second.Slot != 2 || second.CLI != cliworker.Claude || second.State != Connected {
		t.Fatalf("second account = %+v", second)
	}

	rec := owner.do(http.MethodPatch, base+"/claude-2", map[string]string{"label": "  Work  "})
	expect(t, rec, http.StatusOK)
	if a := decode[Account](t, rec); a.Label != "Work" || a.ID != "claude-2" {
		t.Fatalf("patched = %+v", a)
	}
	if a := owner.account(cliworker.Claude); a.Label != "" {
		t.Errorf("the first account got the label: %+v", a)
	}
	expect(t, owner.do(http.MethodPatch, base+"/claude-2", map[string]string{"label": strings.Repeat("x", 41)}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, base+"/claude-2", map[string]string{"label": "two\nlines"}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, base+"/claude-3", map[string]string{"label": "none"}), http.StatusNotFound)
	expect(t, owner.do(http.MethodPatch, base+"/claude-2", map[string]any{}), http.StatusBadRequest)

	expect(t, other.do(http.MethodPatch, base+"/claude-2", map[string]string{"label": "mine"}), http.StatusNotFound)
	expect(t, other.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	expect(t, other.do(http.MethodGet, base+"/claude-2/login", nil), http.StatusNotFound)
	if a := owner.accountByID("claude-2"); a.State != Connected || a.Label != "Work" {
		t.Fatalf("another user changed the owner's account: %+v", a)
	}
	for _, a := range other.list().Accounts {
		if a.ID == "claude-2" {
			t.Errorf("the owner's second account is in another user's list: %+v", a)
		}
	}

	for _, bad := range []string{"claude-1", "claude-10", "claude-s1", "nope"} {
		expect(t, owner.do(http.MethodPost, base+"/"+bad+"/login", map[string]any{}), http.StatusNotFound)
	}

	expect(t, owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	for _, a := range owner.list().Accounts {
		if a.ID == "claude-2" {
			t.Errorf("a disconnected second account is still listed: %+v", a)
		}
	}
	if a := owner.account(cliworker.Claude); a.State != Connected {
		t.Fatalf("disconnecting the second account touched the first: %+v", a)
	}
}

func TestAccountListedWhileItsLoginRuns(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	owner, _ := e.setup()
	owner.startLoginOf("codex-3")
	a := owner.accountByID("codex-3")
	if a.State != Disconnected || a.Login == nil || a.Login.State != cliworker.LoginWaiting || a.Slot != 3 {
		t.Fatalf("account = %+v", a)
	}
}

func TestTurnOnAnotherAccount(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	dirs := e.dirs(e.owner.id)
	first, second := dirs.Config(cliworker.Claude), dirs.ConfigOf(cliworker.Claude, "2")
	conv := e.conversation(e.owner)
	history := []historyEntry{{Role: "user", Text: "remember zup"}, {Role: "assistant", Text: "ok: zup"}}

	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "one"})
	if n := len(turnCalls(t, first)); n != 1 {
		t.Fatalf("turns on the first account = %d", n)
	}

	if err := e.svc.setReconnect(t.Context(), e.pinOf(e.owner.id, cliworker.Claude)); err != nil {
		t.Fatal(err)
	}
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "two", History: history})); d.Status != cliworker.StatusOK {
		t.Fatalf("turn on the second account = %+v", d)
	}
	calls := turnCalls(t, second)
	if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "user: remember zup") || !strings.HasSuffix(calls[0].Prompt, "two") {
		t.Fatalf("second account's turns = %+v", calls)
	}
	if slices.Contains(calls[0].Args, "--resume") {
		t.Error("a new account resumed a session")
	}

	clitest.SignIn(t, "claude", first)
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", map[string]any{}), http.StatusOK)
	e.turn(conv, turnBody{Turn: "t3", CLI: "claude", Model: "default", Prompt: "three", History: history})
	calls = turnCalls(t, first)
	if len(calls) != 2 {
		t.Fatalf("first account's turns = %d", len(calls))
	}
	if slices.Contains(calls[1].Args, "--resume") || !strings.Contains(calls[1].Prompt, "user: remember zup") {
		t.Errorf("back on the first account: args %v, prompt %q", calls[1].Args, calls[1].Prompt)
	}
	e.turn(conv, turnBody{Turn: "t4", CLI: "claude", Model: "default", Prompt: "four", History: history})
	calls = turnCalls(t, first)
	if last := calls[len(calls)-1]; !slices.Contains(last.Args, "--resume") || last.Prompt != "four" {
		t.Errorf("the next turn didn't resume: args %v, prompt %q", last.Args, last.Prompt)
	}
}

func turnCalls(t *testing.T, configDir string) []clitest.Call {
	t.Helper()
	var out []clitest.Call
	for _, c := range clitest.Calls(t, configDir) {
		if len(c.Args) > 0 && c.Args[0] == "-p" {
			out = append(out, c)
		}
	}
	return out
}

func TestManualContinuationUsesSelectedGenerationAndHandsOff(t *testing.T) {
	e, conv, _ := switchEnv(t, false)
	e.owner.connectAccount("claude-2")
	first := e.owner.accountByID("claude").Selection
	second := e.owner.accountByID("claude-2").Selection
	if first == "" || second == "" {
		t.Fatal("missing selections")
	}
	limited := done(e.turn(conv, turnBody{Turn: "one", CLI: "claude", Model: "default", Account: first, Prompt: "finish this"}))
	if !limited.Limited || limited.Status != cliworker.StatusFailed {
		t.Fatalf("failure = %+v", limited)
	}
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	body := turnBody{Turn: "two", CLI: "claude", Model: "default", Account: second, History: history, Prompt: "finish this", Pinned: true}
	if d := done(e.turn(conv, body)); d.Status != cliworker.StatusOK || d.Limited {
		t.Fatalf("continuation = %+v", d)
	}
	calls := turnCalls(t, e.dirs(e.owner.id).ConfigOf(cliworker.Claude, "2"))
	if len(calls) != 1 || slices.Contains(calls[0].Args, "--resume") || !strings.Contains(calls[0].Prompt, "remember zup") {
		t.Fatalf("hand-off = %+v", calls)
	}
	principal, err := conversations.PrincipalOf(t.Context(), e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.svc.LastAccount(t.Context(), principal, "cli-claude"); got != second {
		t.Fatalf("last = %q", got)
	}
	if got, err := e.svc.CanSelect(t.Context(), principal, "cli-codex", "default", second); got || err != nil {
		t.Fatalf("other CLI = %v, %v", got, err)
	}
	if got, err := e.svc.CanSelect(t.Context(), principal, "cli-claude", "unknown", second); got || err != nil {
		t.Fatalf("unknown model = %v, %v", got, err)
	}
	e.other.connectAccount("claude-2")
	body.Turn = "foreign"
	if d := done(e.turn(e.conversation(e.other), body)); d.Status != cliworker.StatusFailed {
		t.Fatalf("another user's generation ran: %+v", d)
	}
	mode := func(m string) {
		expect(t, e.owner.do(http.MethodPatch, sharedPath(e.ws)+"/modes", map[string]any{"default_mode": m}), http.StatusOK)
	}
	mode("shared")
	body.Turn = "shared"
	if d := done(e.turn(conv, body)); d.Status != cliworker.StatusFailed {
		t.Fatalf("shared only: %+v", d)
	}
	mode("own")
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	e.owner.connectAccount("claude-2")
	body.Turn = "replaced"
	if d := done(e.turn(conv, body)); d.Status != cliworker.StatusFailed {
		t.Fatalf("slot reused: %+v", d)
	}
}

func TestExplicitAccountStopsAtLimitEvenWithSwitchingEnabled(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	selection := e.owner.accountByID("claude").Selection
	body := turnBody{Turn: "limited", CLI: "claude", Model: "default", Account: selection, Prompt: "stay here"}
	if d := done(e.turn(conv, body)); !d.Limited || d.Status != cliworker.StatusFailed {
		t.Fatalf("explicit account switched away: %+v", d)
	}
	if len(models.list()) != 0 || len(turnCalls(t, e.dirs(e.owner.id).Config(cliworker.Codex))) != 0 {
		t.Fatal("a different account was used")
	}
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "network unavailable"})
	e.svc.SetLimitWaits(&conversations.Service{})
	body.Turn = "unrelated"
	if d := done(e.turn(conv, body)); d.Limited || d.Status != cliworker.StatusFailed {
		t.Fatalf("earlier usage confused with the current failure: %+v", d)
	}
}

func TestExplicitAccountOnlyReportsTheRequestedModelsLimit(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	selection := e.owner.accountByID("claude").Selection
	dir := e.dirs(e.owner.id).Config(cliworker.Claude)
	clitest.WriteScenario(t, dir, clitest.Scenario{RejectedWindow: "seven_day_opus", Fail: "execution failed"})
	for i, model := range []string{"sonnet", "opus", "opus"} {
		body := turnBody{Turn: fmt.Sprintf("request%d", i), CLI: "claude", Model: model, Account: selection, Prompt: "stay here"}
		if d := done(e.turn(conv, body)); d.Status != cliworker.StatusFailed || d.Limited != (model == "opus") {
			t.Fatalf("%s on selected account: %+v", model, d)
		}
	}
	if len(turnCalls(t, dir)) != 3 || len(models.list()) != 0 || len(turnCalls(t, e.dirs(e.owner.id).Config(cliworker.Codex))) != 0 {
		t.Fatal("the selected account was not used for every turn")
	}
}

func TestSelectedAccountDoesNotStartWhenTheWorkspaceTurnsSharedOnlyDuringPreparation(t *testing.T) {
	e, conv, _ := switchEnv(t, false)
	selection := e.owner.accountByID("claude").Selection
	ff := newFakeFiles()
	ff.onPrep = func() {
		if _, err := e.db.Exec(`INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (?, 'shared')
			ON CONFLICT(workspace_id) DO UPDATE SET default_mode = 'shared'`, e.ws); err != nil {
			t.Error(err)
		}
	}
	e.svc.SetFiles(ff)
	dir := e.dirs(e.owner.id).Config(cliworker.Claude)
	before := len(turnCalls(t, dir))
	d := done(e.turn(conv, turnBody{Turn: "raced", CLI: "claude", Model: "default", Account: selection, Prompt: "go"}))
	if len(ff.turns()) != 1 || d.Status != cliworker.StatusFailed || d.Limited {
		t.Fatalf("prepared %d times, done = %+v", len(ff.turns()), d)
	}
	if got := len(turnCalls(t, dir)); got != before {
		t.Fatalf("the personal account ran %d turns after the workspace turned shared only", got-before)
	}
}

func TestSignInWaitFollowsTheSelectedAccountNotTheAutomaticOne(t *testing.T) {
	e, conv, _ := switchEnv(t, false)
	e.owner.connectAccount("claude-2")
	second := e.owner.accountByID("claude-2").Selection
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = ? WHERE user_id = ? AND cli = 'claude' AND slot = 2`, string(Reconnect), e.owner.id); err != nil {
		t.Fatal(err)
	}
	wait := func(account string) string {
		t.Helper()
		code, _, body := e.post(conv, "/cli/wait", map[string]string{"cli": "claude", "account": account})
		if code != http.StatusOK {
			t.Fatalf("wait = %d %s", code, body)
		}
		return body
	}
	if body := wait(""); !strings.Contains(body, `"connected"`) {
		t.Fatalf("automatic wait = %s", body)
	}
	if body := wait(second); !strings.Contains(body, `"reconnect"`) {
		t.Fatalf("selected wait = %s", body)
	}
	expect(t, e.owner.do(http.MethodDelete, base+"/claude-2", nil), http.StatusNoContent)
	if body := wait(second); !strings.Contains(body, `"connected"`) {
		t.Fatalf("a removed slot kept the wait open: %s", body)
	}
}
