//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

func TestAFirstTurnOnOpenCodesFreeModelsIsRefusedWhenThePolicyDeniesPersonalLogins(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.other)
	o.policy(o.ws, denyPersonalLogins)

	code, _, body := o.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if got := o.prompts(); got != 0 {
		t.Fatalf("OpenCode was sent %d prompts", got)
	}
	var rows int
	if err := o.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE user_id = ?`, o.other.id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a refused turn made %d accounts, %v", rows, err)
	}
	if got := policytest.Denials(t, o.db, o.other.id, agentpolicy.ReasonPersonalCLI); got != 1 {
		t.Fatalf("a refused turn recorded %d denials, want 1", got)
	}
}

func (o openCodeTurns) admitFree() error {
	o.t.Helper()
	return o.svc.AdmitTurn(context.Background(), conversations.Principal{Workspace: o.ws, User: o.other.id}, "cli-opencode", "default", "")
}

func (o openCodeTurns) offered(c *client) int {
	o.t.Helper()
	kept, err := o.svc.PermitChoices(context.Background(), o.ws, c.id, cliChoices(cliworker.OpenCode))
	if err != nil {
		o.t.Fatal(err)
	}
	return len(kept)
}

func TestAMessageToOpenCodesFreeModelsIsRefusedBeforeItIsSentOnlyUnderThePolicy(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	o.policy(o.ws, func(*agentpolicy.Update) {})
	if err := o.admitFree(); err != nil || o.offered(o.other) != 1 {
		t.Fatalf("with a policy that denies nothing: %v, offered %d", err, o.offered(o.other))
	}

	o.policy(o.ws, denyPersonalLogins)
	if denied, ok := agentpolicy.AsDenied(o.admitFree()); !ok || denied.Reason != agentpolicy.ReasonPersonalCLI {
		t.Fatalf("under the policy = %v, want the denial", denied)
	}
	if got := o.offered(o.other); got != 0 {
		t.Fatalf("the model list still offers OpenCode: %d", got)
	}
	recorded := policytest.AllDenials(t, o.db)
	err := o.svc.CheckTurn(context.Background(), conversations.Principal{Workspace: o.ws, User: o.other.id}, "cli-opencode", "default", "")
	if _, ok := agentpolicy.AsDenied(err); !ok || policytest.AllDenials(t, o.db) != recorded {
		t.Fatalf("a check = %v, and it recorded %d denials", err, policytest.AllDenials(t, o.db)-recorded)
	}

	o.svc.SetPolicy(policytest.Failing{})
	err = o.admitFree()
	if _, denied := agentpolicy.AsDenied(err); err == nil || denied {
		t.Fatalf("with a policy that can't be read = %v, want an error", err)
	}
}

func TestAnUnreadablePolicyStopsAFirstTurnOnTheFreeModels(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.other)
	o.svc.SetPolicy(policytest.Failing{})
	code, _, body := o.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})
	if code != http.StatusInternalServerError || o.prompts() != 0 {
		t.Fatalf("turn = %d %s, prompts = %d", code, body, o.prompts())
	}
}

func TestALaterTurnOnTheFreeModelsIsRefusedToo(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	conv := o.conversation(o.other)
	if d := done(o.turn(conv, turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	o.policy(o.ws, denyPersonalLogins)
	code, _, body := o.post(conv, "/cli/turn", turnBody{Turn: "t2", CLI: "opencode", Model: "default", Prompt: "again"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if o.prompts() != 1 {
		t.Fatalf("prompts = %d", o.prompts())
	}
}

func TestAccountSwitchingDoesNotLetAFirstTurnOnTheFreeModelsThrough(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	o.other.connect(cliworker.Claude)
	o.other.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}}})
	conv := o.conversation(o.other)
	o.policy(o.ws, denyPersonalLogins)
	code, _, body := o.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if calls := clitest.Calls(t, o.dirs(o.other.id).Config(cliworker.Claude)); len(calls) != 0 || o.prompts() != 0 {
		t.Fatalf("Claude ran %d times, OpenCode %d", len(calls), o.prompts())
	}
}

func TestAnAssistantThatNamesNoModelIsRefusedWhenThePolicyLeavesOnlyTheFreeModels(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.convs.SetAccountSelector(a.svc)
	a.convs.SetContinueModels(func(context.Context, conversations.Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return cliChoices(cliworker.OpenCode), nil
	})
	who := a.grant(a.owner, "automatic", "ask")
	a.policy(a.ws, denyPersonalLogins)
	_, err := a.convs.AssistantOpen(t.Context(), who, conversations.AssistantPrompt{Prompt: "text"})
	if denied, ok := agentpolicy.AsDenied(err); !ok || denied.Reason != agentpolicy.ReasonPersonalCLI {
		t.Fatalf("an assistant's start = %v, want the policy's refusal", err)
	}
	if sent := a.rt.inputs(); len(sent) != 0 {
		t.Fatalf("%d prompts were sent", len(sent))
	}
}
