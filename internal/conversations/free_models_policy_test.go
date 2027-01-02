package conversations

import (
	"context"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

var (
	openCodeChoice = providers.Choice{Provider: "cli-opencode", Scope: providers.ScopeCLI, Models: []providers.ModelChoice{{ID: "default"}}}
	backupChoice   = providers.Choice{Provider: "backup", Scope: providers.ScopeInstance, Models: []providers.ModelChoice{{ID: "b-1"}}}
)

func (e *env) offers(choices ...providers.Choice) {
	e.svc.SetContinueModels(func(_ context.Context, _ Principal, stop func(providers.Choice) bool) ([]providers.Choice, error) {
		var out []providers.Choice
		for _, c := range choices {
			out = append(out, c)
			if stop != nil && stop(c) {
				break
			}
		}
		return out, nil
	})
}

func TestAStartWithNoModelNeverFallsToAPersonalCodingAgentThePolicyDenies(t *testing.T) {
	for _, kind := range []string{"routine", "app"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			on := true
			e.svc.SetAccountSelector(deniedSelection{testSelection{owner.id}, agentpolicy.ReasonPersonalCLI, &on})
			start := func(key string) (Started, error) {
				return e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: kind, Key: kind + ":" + key}, Title: "T", Prompt: "go"})
			}

			e.offers(openCodeChoice)
			created := len(e.rt.created)
			_, err := start("1")
			if denied, ok := agentpolicy.AsDenied(err); !ok || denied.Reason != agentpolicy.ReasonPersonalCLI {
				t.Fatalf("a start with only OpenCode = %v, want the policy's refusal", err)
			}
			if len(e.rt.created) != created {
				t.Fatal("a refused start made a conversation")
			}

			e.offers(openCodeChoice, backupChoice)
			started, err := start("2")
			if err != nil {
				t.Fatal(err)
			}
			if got := e.rt.models[started.Conversation.agentID]; got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
				t.Fatalf("the start used %+v, want the model the policy allows", got)
			}
		})
	}
}

func TestAChatWithNoModelSkipsAPersonalCodingAgentOnlyWhenThePolicyDeniesIt(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	on := false
	e.svc.SetAccountSelector(deniedSelection{testSelection{owner.id}, agentpolicy.ReasonPersonalCLI, &on})
	e.offers(openCodeChoice, backupChoice)
	if got := e.modelOf(owner.create(ws, nil)); got.Provider != "cli-opencode" {
		t.Fatalf("with no policy the chat's model is %+v, want the catalogue's first", got)
	}

	on = true
	if got := e.modelOf(owner.create(ws, nil)); got.Provider != "backup" {
		t.Fatalf("under the policy the chat's model is %+v, want the next one it allows", got)
	}
	e.offers(openCodeChoice)
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{})), "personal_cli_denied")
}
