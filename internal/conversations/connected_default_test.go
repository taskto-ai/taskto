package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/chatprefs"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/usage"
)

var freeChoice = providers.Choice{Provider: "cli-opencode", Scope: providers.ScopeCLI, Via: providers.ViaFreeModels, Models: []providers.ModelChoice{{ID: "default"}}}

func teamChoice(ws int64) providers.Choice {
	return providers.Choice{Provider: fmt.Sprintf("ws%d-team", ws), Scope: providers.ScopeWorkspace, Models: []providers.ModelChoice{{ID: "small"}}}
}

func TestANewChatStartsOnTheConnectedServiceAndAnExistingOneKeepsItsModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.offers(freeChoice)
	before := owner.create(ws, nil)
	if got := e.modelOf(before); got.Provider != "cli-opencode" {
		t.Fatalf("with nothing connected the chat is on %+v", got)
	}
	e.offers(freeChoice, teamChoice(ws))
	if got := e.modelOf(owner.create(ws, nil)); got != (agentrt.ModelRef{Provider: teamChoice(ws).Provider, ModelID: "small"}) {
		t.Fatalf("with a connected service a new chat is on %+v", got)
	}
	if got := e.modelOf(before); got.Provider != "cli-opencode" {
		t.Fatalf("the chat that existed moved to %+v", got)
	}
	shown, err := e.svc.ChatPreferences(t.Context(), ws, owner.id)
	if err != nil || shown.Effective.Model == nil || shown.Effective.Model.Provider != teamChoice(ws).Provider {
		t.Fatalf("the chat box shows %+v, %v", shown.Effective.Model, err)
	}
}

func TestAPersonsSavedDefaultWinsOverTheConnectedService(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.offers(freeChoice, teamChoice(ws))
	owner.expect(http.StatusOK, http.MethodPut, prefsPath(ws), map[string]any{"model": map[string]string{"provider": "cli-opencode", "model_id": "default"}})
	if got := e.modelOf(owner.create(ws, map[string]any{"defaults": "all"})); got.Provider != "cli-opencode" {
		t.Fatalf("the chat is on %+v, want the person's own default", got)
	}
	shown, err := e.svc.ChatPreferences(t.Context(), ws, owner.id)
	if err != nil || shown.Effective.Model == nil || shown.Effective.Model.Provider != "cli-opencode" {
		t.Fatalf("the chat box shows %+v, %v, want the person's own default", shown.Effective.Model, err)
	}
}

func TestTheFreeModelsReplaceARefusedServiceOnlyWhenThePolicyNamesThem(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.offers(freeChoice, teamChoice(ws))
	start := func(key string) (Started, error) {
		return e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: key}, Title: "T", Prompt: "go"})
	}
	shown := func() *chatprefs.Model {
		prefs, err := e.svc.ChatPreferences(t.Context(), ws, owner.id)
		if err != nil {
			t.Fatal(err)
		}
		return prefs.Effective.Model
	}

	e.allowOnly(ws, owner.id, "gateway/large")
	created := len(e.rt.created)
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{})), "model_not_allowed")
	if _, err := start("app:1"); !isPolicyDenied(err) {
		t.Fatalf("an app's start = %v, want the policy's refusal", err)
	}
	if len(e.rt.created) != created || shown() != nil {
		t.Fatalf("a refused start made a conversation, or the chat box shows %+v", shown())
	}

	e.allowOnly(ws, owner.id, "cli-opencode/default")
	if got := e.modelOf(owner.create(ws, nil)); got.Provider != "cli-opencode" {
		t.Fatalf("with the free models named a chat is on %+v", got)
	}
	started, err := start("app:2")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rt.models[started.Conversation.agentID]; got.Provider != "cli-opencode" {
		t.Fatalf("with the free models named an app's start is on %+v", got)
	}
	if got := shown(); got == nil || got.Provider != "cli-opencode" {
		t.Fatalf("with the free models named the chat box shows %+v", got)
	}
	if got, err := e.svc.assistantDefault(t.Context(), ws, owner.id); !isPolicyDenied(err) {
		t.Fatalf("an assistant gets %+v, %v, want the refusal and no coding agent", got, err)
	}
}

func TestAStartThatNamesNoModelRunsOnTheConnectedService(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.offers(freeChoice, teamChoice(ws))
	started, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "app:1"}, Title: "T", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rt.models[started.Conversation.agentID]; got.Provider != teamChoice(ws).Provider {
		t.Fatalf("the start ran on %+v", got)
	}
}

func TestAnAssistantThatNamesNoModelNeverGetsACodingAgentWhenAServiceIsConnected(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	claude := providers.Choice{Provider: "cli-claude", Scope: providers.ScopeCLI, Models: []providers.ModelChoice{{ID: "default"}}}
	e.offers(freeChoice, claude, teamChoice(ws))
	if got, err := e.svc.assistantDefault(t.Context(), ws, owner.id); err != nil || got.Provider != teamChoice(ws).Provider {
		t.Fatalf("an assistant's model = %+v, %v, want the workspace's service", got, err)
	}
	if got := e.modelOf(owner.create(ws, nil)); got.Provider != "cli-claude" {
		t.Fatalf("the person's own new chat is on %+v, want their coding agent", got)
	}
}

func TestAServiceOverTheSpendingCapIsNotReplacedByTheFreeModels(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	e.offers(freeChoice, providersChoice(provider))
	c := owner.create(ws, nil)
	if got := e.modelOf(c); got.Provider != provider {
		t.Fatalf("over the cap a new chat is on %+v, want the workspace's service", got)
	}
	before := e.submitted()
	wantBudgetExceeded(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})))
	if got := e.modelOf(c); got.Provider != provider || e.submitted() != before {
		t.Fatalf("after the refusal the chat is on %+v and %d messages were sent", got, e.submitted()-before)
	}
}
