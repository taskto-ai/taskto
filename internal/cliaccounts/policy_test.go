//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func (e *turnEnv) policy(workspace int64, change func(u *agentpolicy.Update)) {
	e.t.Helper()
	service := agentpolicy.New(e.db)
	current, err := service.Get(context.Background(), workspace)
	if err != nil {
		e.t.Fatal(err)
	}
	u := agentpolicy.Update{
		Version: &current.Version, DeniedClasses: &current.DeniedClasses, AllowedModels: &current.AllowedModels,
		DenyPersonalProviders: &current.DenyPersonalProviders, DenyPersonalCLILogins: &current.DenyPersonalCLILogins,
		AllowAll: &current.AllowAll, DeniedSpaces: &current.DeniedSpaces,
	}
	change(&u)
	if _, _, err := service.Save(context.Background(), workspace, e.owner.id, u); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetPolicy(service)
}

func allowModels(models ...string) func(*agentpolicy.Update) {
	return func(u *agentpolicy.Update) { u.AllowedModels = &models }
}

func denyPersonalLogins(u *agentpolicy.Update) {
	on := true
	u.DenyPersonalCLILogins = &on
}

func wantTurnDenied(t *testing.T, code int, body, reason string) {
	t.Helper()
	var got struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusForbidden ||
		got.Code != string(apierr.CodeAgentPolicyModelDenied) || got.Params["reason"] != reason {
		t.Fatalf("turn = %d %s, want %s with reason %s", code, body, apierr.CodeAgentPolicyModelDenied, reason)
	}
}

func TestATurnOnAPersonalLoginIsRefusedWhenThePolicyDeniesPersonalLogins(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.policy(e.ws, denyPersonalLogins)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
}

func TestATurnOnAModelOutsideTheAllowListIsRefused(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.policy(e.ws, allowModels("cli-codex/default"))

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "model_not_allowed")

	e.policy(e.ws, allowModels("cli-claude/default"))
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

func TestAnotherWorkspacesPolicyNeverBindsATurn(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	other := e.secondWorkspace(e.owner)
	if _, err := e.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, other, e.owner.id); err != nil {
		t.Fatal(err)
	}
	e.policy(other, func(u *agentpolicy.Update) {
		denyPersonalLogins(u)
		allowModels("cli-codex/default")(u)
	})
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

type unreadablePolicy struct{}

func (unreadablePolicy) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errors.New("the policy can't be read")
}

func TestATurnIsRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.svc.SetPolicy(unreadablePolicy{})

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if code != http.StatusInternalServerError {
		t.Fatalf("turn = %d %s", code, body)
	}
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
}

func TestSwitchingNeverMovesATurnToAnAccountThePolicyDenies(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	e.policy(e.ws, allowModels("cli-claude/default"))

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status == cliworker.StatusOK || len(models.refs) != 0 {
		t.Fatalf("done = %+v, model changes %v", d, models.refs)
	}
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Fatalf("a denied account ran %d times", len(calls))
	}
}

func TestSwitchingNeverMovesATurnToAPersonalLoginWhenThePolicyDeniesThem(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	e.policy(e.ws, denyPersonalLogins)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if len(models.refs) != 0 {
		t.Fatalf("model changes %v", models.refs)
	}
}

func TestSwitchingNeverMovesATurnToAModelThePolicyDenies(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.provide(mine(e, "api"), "big")
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, modelEntry(mine(e, "api"), "big")}})
	e.policy(e.ws, allowModels("cli-claude/default"))

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Continue || len(models.refs) != 0 {
		t.Fatalf("done = %+v, model changes %v", d, models.refs)
	}
}

func TestAModelThePolicyDeniesIsNotQueueable(t *testing.T) {
	e := newTurnEnv(t)
	e.provide(mine(e, "api"), "big")
	ok, err := e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big")
	if err != nil || !ok {
		t.Fatalf("queueable before the policy = %v, %v", ok, err)
	}
	e.policy(e.ws, allowModels("cli-claude/default"))
	ok, err = e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big")
	if err != nil || ok {
		t.Fatalf("queueable under the policy = %v, %v", ok, err)
	}
}

func TestAPersonalAccountTheWorkspaceDeniesCannotBeSelected(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	p, err := conversations.PrincipalOf(context.Background(), e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	selection := e.owner.accountByID("claude").Selection
	ok, err := e.svc.CanSelect(context.Background(), p, "cli-claude", "default", selection)
	if err != nil || !ok {
		t.Fatalf("selectable before the policy = %v, %v", ok, err)
	}
	if err := e.svc.AdmitTurn(context.Background(), p, "cli-claude", "default", selection); err != nil {
		t.Fatalf("admitted before the policy: %v", err)
	}
	e.policy(e.ws, denyPersonalLogins)
	ok, err = e.svc.CanSelect(context.Background(), p, "cli-claude", "default", selection)
	if denied, isDenied := agentpolicy.AsDenied(err); ok || !isDenied || denied.Reason != agentpolicy.ReasonPersonalCLI {
		t.Fatalf("selectable under the policy = %v, %v, want the denial", ok, err)
	}
	for _, account := range []string{selection, ""} {
		err = e.svc.AdmitTurn(context.Background(), p, "cli-claude", "default", account)
		if denied, isDenied := agentpolicy.AsDenied(err); !isDenied || denied.Reason != agentpolicy.ReasonPersonalCLI {
			t.Fatalf("a turn on account %q under the policy = %v, want the denial", account, err)
		}
	}
	if err := e.svc.AdmitTurn(context.Background(), p, "script", "x", ""); err != nil {
		t.Fatalf("a provider that is not a CLI: %v", err)
	}
}
