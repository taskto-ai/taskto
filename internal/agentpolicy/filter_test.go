package agentpolicy

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/providers"
)

func offered() []providers.Choice {
	models := func(ids ...string) []providers.ModelChoice {
		out := make([]providers.ModelChoice, len(ids))
		for i, id := range ids {
			out[i] = providers.ModelChoice{ID: id, Name: id}
		}
		return out
	}
	return []providers.Choice{
		{Provider: "acme", Name: "Acme", Scope: providers.ScopeInstance, Models: models("a", "b"), Listed: models("c")},
		{Provider: "u1-mine", Name: "Mine", Scope: providers.ScopeUser, Models: models("p")},
		{Provider: "ws1-team", Name: "Team", Scope: providers.ScopeWorkspace, Models: models("t")},
		{Provider: "cli-claude", Name: "Claude", Scope: providers.ScopeCLI, Models: models("default")},
		{Provider: "empty", Name: "Empty", Scope: providers.ScopeInstance, Models: models()},
	}
}

func ids(choices []providers.Choice) map[string][]string {
	out := map[string][]string{}
	for _, c := range choices {
		var list []string
		for _, m := range c.Models {
			list = append(list, m.ID)
		}
		for _, m := range c.Listed {
			list = append(list, "listed:"+m.ID)
		}
		out[c.Provider] = list
	}
	return out
}

func TestWithNoPolicyEveryChoiceIsOfferedAsItWas(t *testing.T) {
	w := newWorld(t)
	got, err := PermitChoices(t.Context(), w.svc, w.ws, offered())
	if err != nil || !reflect.DeepEqual(got, offered()) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAnAllowListOfOneModelOffersThatModelAlone(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.svc.Save(t.Context(), w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = []string{"acme/a"} })); err != nil {
		t.Fatal(err)
	}
	got, err := PermitChoices(t.Context(), w.svc, w.ws, offered())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"acme": {"a"}, "empty": nil}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("offered %v, want %v", ids(got), want)
	}
}

func TestAListedModelTheAllowListNamesStaysAndOneItDoesNotIsHidden(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.svc.Save(t.Context(), w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = []string{"acme/c"} })); err != nil {
		t.Fatal(err)
	}
	got, err := PermitChoices(t.Context(), w.svc, w.ws, offered())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"acme": {"listed:c"}, "empty": nil}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("offered %v, want %v", ids(got), want)
	}
}

func TestDeniedPersonalProvidersAreAbsentFromTheOfferedLists(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.svc.Save(t.Context(), w.ws, w.ann, update(0, func(p *Policy) { p.DenyPersonalProviders = true })); err != nil {
		t.Fatal(err)
	}
	got, err := PermitChoices(t.Context(), w.svc, w.ws, offered())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ids(got)["u1-mine"]; ok {
		t.Fatalf("a personal provider was offered: %v", ids(got))
	}
	for _, kept := range []string{"acme", "ws1-team", "cli-claude"} {
		if _, ok := ids(got)[kept]; !ok {
			t.Fatalf("%s was hidden: %v", kept, ids(got))
		}
	}
}

func TestTheFilterReadsThePolicyOfTheWorkspaceItIsAskedFor(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.svc.Save(t.Context(), w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = []string{"acme/a"} })); err != nil {
		t.Fatal(err)
	}
	got, err := PermitChoices(t.Context(), w.svc, w.other, offered())
	if err != nil || !reflect.DeepEqual(got, offered()) {
		t.Fatalf("another workspace was filtered by this one's policy: %+v, %v", got, err)
	}
}

func TestAPolicyThatCannotBeReadFailsTheListAndNeverOffersEverything(t *testing.T) {
	w := newWorld(t)
	w.exec(`DROP TABLE agent_policies`)
	got, err := PermitChoices(t.Context(), w.svc, w.ws, offered())
	if err == nil || got != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, denied := AsDenied(err); denied {
		t.Fatal("a read error was reported as a denial")
	}
	if _, err := PermitChoices(t.Context(), nil, w.ws, offered()); !errors.Is(err, ErrNoPolicy) {
		t.Fatalf("no policy: %v", err)
	}
}

func TestFilteringTheOfferedListRecordsNoRefusal(t *testing.T) {
	w := newWorld(t)
	rec := &recorder{}
	w.svc.WithRecorder(rec)
	if _, _, err := w.svc.Save(t.Context(), w.ws, w.ann, update(0, func(p *Policy) { p.AllowedModels = []string{"acme/a"} })); err != nil {
		t.Fatal(err)
	}
	if _, err := PermitChoices(t.Context(), w.svc, w.ws, offered()); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 0 {
		t.Fatalf("recorded %+v", rec.got)
	}
}

type invalidFor struct{ id string }

func (a invalidFor) Admit(_ context.Context, r Request) (Decision, error) {
	if r.Model == "acme/"+a.id {
		return Decision{}, ErrInvalidRequest
	}
	return Decision{Allowed: true}, nil
}

func TestAModelTheCheckCannotNameIsNotOfferedInsteadOfFailingTheList(t *testing.T) {
	got, err := PermitChoices(t.Context(), invalidFor{id: "b"}, 1, offered())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a"}; !reflect.DeepEqual(ids(got)["acme"][:1], want) || len(ids(got)["acme"]) != 2 {
		t.Fatalf("offered %v", ids(got)["acme"])
	}
}
