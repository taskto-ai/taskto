package conversations

import (
	"context"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

func (e *env) walkedChoices(choices []providers.Choice) *[]string {
	var walked []string
	e.svc.SetContinueModels(func(_ context.Context, _ Principal, stop func(providers.Choice) bool) ([]providers.Choice, error) {
		var out []providers.Choice
		for _, c := range choices {
			walked = append(walked, c.Provider)
			out = append(out, c)
			if stop != nil && stop(c) {
				break
			}
		}
		return out, nil
	})
	return &walked
}

func TestTheDefaultModelStopsLookingAtAnOperatorModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	own := fmt.Sprintf("u%d-home", owner.id)
	walked := e.walkedChoices([]providers.Choice{
		{Provider: own, Scope: providers.ScopeUser, Models: []providers.ModelChoice{{ID: "m"}}},
		{Provider: "script", Scope: providers.ScopeInstance, Models: []providers.ModelChoice{{ID: "script-1"}}},
		{Provider: "cli-claude", Scope: providers.ScopeCLI, Models: []providers.ModelChoice{{ID: "default"}}},
		{Provider: "cli-codex", Scope: providers.ScopeCLI, Models: []providers.ModelChoice{{ID: "default"}}},
	})
	owner.create(ws, nil)
	e.rt.mu.Lock()
	created := e.rt.created
	e.rt.mu.Unlock()
	if len(created) != 1 || created[0] != (agentrt.ModelRef{Provider: "script", ModelID: "script-1"}) {
		t.Fatalf("a conversation with no model was created on %+v, want the operator's model", created)
	}
	if len(*walked) != 2 || (*walked)[1] != "script" {
		t.Fatalf("the model list was read through %v, want it to stop at the operator's model", *walked)
	}
}

func TestTheDefaultModelStillFallsBackToAnAccountAfterReadingEveryChoice(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	own := fmt.Sprintf("u%d-home", owner.id)
	walked := e.walkedChoices([]providers.Choice{
		{Provider: own, Scope: providers.ScopeUser, Models: []providers.ModelChoice{{ID: "m"}}},
		{Provider: "cli-claude", Scope: providers.ScopeCLI, Models: []providers.ModelChoice{}},
	})
	owner.create(ws, nil)
	e.rt.mu.Lock()
	created := e.rt.created
	e.rt.mu.Unlock()
	if len(created) != 1 || created[0] != (agentrt.ModelRef{Provider: own, ModelID: "m"}) {
		t.Fatalf("a conversation with no model was created on %+v, want the creator's account", created)
	}
	if len(*walked) != 2 {
		t.Fatalf("the model list was read through %v, want every choice", *walked)
	}
}

func TestTheContinueListIsNeverShortened(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	asked := 0
	e.svc.SetContinueModels(func(_ context.Context, _ Principal, stop func(providers.Choice) bool) ([]providers.Choice, error) {
		asked++
		if stop != nil {
			t.Fatal("the continue list was asked to stop early")
		}
		return e.runnable, nil
	})
	listing := path(ws, fmt.Sprintf("/%d/continue-models", conv.ID))
	got := decode[ContinueModels](t, owner.expect(200, "GET", listing, nil)).Providers
	if len(got) != len(e.runnable) || asked == 0 {
		t.Fatalf("the continue list = %+v after %d reads, want all %d choices", got, asked, len(e.runnable))
	}
}
