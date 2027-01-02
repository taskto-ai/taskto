package providers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func cliNeedingSetup(reason Reason) Readiness {
	return func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
		out := make([]Choice, len(choices))
		for i, c := range choices {
			out[i] = c.With(func(ModelChoice) Verdict { return Verdict{State: StateNeedsSetup, Reason: reason} })
		}
		return out, nil
	}
}

func findChoice(t *testing.T, list ModelsReply, provider string) Choice {
	t.Helper()
	for _, c := range list.Providers {
		if c.Provider == provider {
			return c
		}
	}
	t.Fatalf("no %s in %+v", provider, list.Providers)
	return Choice{}
}

const gatewayWithModels = `{"id":"gateway","kind":"openai-compatible","name":"Gateway","baseUrl":"https://gw.example.com/v1","apiKey":{"env":"GATEWAY_KEY"},"models":[{"id":"m1"}]}`

var claudeChoice = []CLIProvider{{CLI: "claude", Name: "Claude Code", Models: []ModelChoice{{ID: "default", Name: "Claude Code"}}}}

func TestEveryChoiceAndModelCarriesItsReadiness(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	srv := newCatalogueServer(t)
	e.modelsFeed(gatewayWithModels, claudeChoice)
	e.api.SetReadiness(cliNeedingSetup(ReasonCLINotConnected))
	team := decode[Account](t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))))
	expect(t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("providers/%d/listed-models", team.ID)), nil), http.StatusOK)
	mine := decode[Account](t, member.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)))

	rec := member.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	list := decode[ModelsReply](t, rec)

	for _, name := range []string{"gateway", team.Provider, mine.Provider} {
		c := findChoice(t, list, name)
		if c.State != StateReady || c.Reason != "" {
			t.Fatalf("%s: %q %q, want ready", name, c.State, c.Reason)
		}
		for _, m := range append(append([]ModelChoice{}, c.Models...), c.Listed...) {
			if m.State != StateReady {
				t.Fatalf("%s model %s is %q", name, m.ID, m.State)
			}
		}
	}
	cli := findChoice(t, list, "cli-claude")
	if cli.State != StateNeedsSetup || cli.Reason != ReasonCLINotConnected || cli.Models[0].State != StateNeedsSetup {
		t.Fatalf("a CLI the person hasn't connected: %+v", cli)
	}
	if list.Default == nil || *list.Default != (DefaultModel{Provider: "gateway", ModelID: "m1"}) {
		t.Fatalf("default = %+v, want the operator's first model", list.Default)
	}
}

func TestACLIThatIsReadyBeatsAPersonalAccountForTheDefaultButNotAnOperatorModel(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	expect(t, owner.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)), http.StatusCreated)
	e.modelsFeed(`{"id":"gateway","kind":"openai-compatible","name":"Gateway","baseUrl":"https://gw.example.com/v1","apiKey":{"env":"GATEWAY_KEY"},"models":[]}`, claudeChoice)
	e.api.SetReadiness(func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
		out := make([]Choice, len(choices))
		for i, c := range choices {
			out[i] = c.With(func(ModelChoice) Verdict { return Ready })
		}
		return out, nil
	})
	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	list := decode[ModelsReply](t, rec)
	if list.Default == nil || list.Default.Provider != "cli-claude" {
		t.Fatalf("default = %+v, want the ready CLI", list.Default)
	}
	if c := findChoice(t, list, "gateway"); c.State != StateUnavailable || c.Reason != ReasonNoModels {
		t.Fatalf("an operator provider with no models: %q %q", c.State, c.Reason)
	}
}

func TestWhenNothingCanRunTheDefaultIsNullAndTheChoicesStayListed(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	e.modelsFeed(`{"id":"gateway","kind":"openai-compatible","name":"Gateway","baseUrl":"https://gw.example.com/v1","apiKey":{"env":"GATEWAY_KEY"},"models":[]}`, claudeChoice)
	e.api.SetReadiness(cliNeedingSetup(ReasonCLIReconnect))

	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"default":null`) {
		t.Fatalf("the reply has no null default: %s", rec.Body.String())
	}
	list := decode[ModelsReply](t, rec)
	if len(list.Providers) != 2 || list.Default != nil {
		t.Fatalf("list = %+v", list)
	}
	if c := findChoice(t, list, "cli-claude"); c.State != StateNeedsSetup || c.Reason != ReasonCLIReconnect {
		t.Fatalf("a CLI that needs a new sign-in stays listed as needing setup: %q %q", c.State, c.Reason)
	}
}

func TestWithoutAReadinessFunctionCLIChoicesAreUnavailableAndOthersStillReady(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	e.modelsFeed(gatewayWithModels, claudeChoice)
	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	list := decode[ModelsReply](t, rec)
	if c := findChoice(t, list, "cli-claude"); c.State != StateUnavailable || c.Reason != ReasonCLIOff {
		t.Fatalf("a CLI with no readiness reader: %q %q", c.State, c.Reason)
	}
	if c := findChoice(t, list, "gateway"); c.State != StateReady {
		t.Fatalf("an operator model: %q", c.State)
	}
}

func TestAListedModelIsReadyButNeverTheDefault(t *testing.T) {
	listedOnly := Choice{Provider: "u1-x", Scope: ScopeUser, Models: []ModelChoice{}, Listed: []ModelChoice{{ID: "only-listed"}}}
	labelled := Judge(listedOnly)
	if labelled.State != StateReady || labelled.Listed[0].State != StateReady {
		t.Fatalf("a choice with only listed models: %+v", labelled)
	}
	if d := DefaultOf(RunnableOf([]Choice{labelled})); d != nil {
		t.Fatalf("default = %+v: the interactive default has only ever used the first configured model", d)
	}
	kept := RunnableOf([]Choice{labelled})
	if len(kept) != 1 || kept[0].Listed[0].ID != "only-listed" {
		t.Fatalf("a listed model stays runnable: %+v", kept)
	}
	if kept[0].Models == nil {
		t.Fatalf("an empty model list must stay [] and not become null: %+v", kept[0])
	}
}

func TestTheDefaultPrefersInstanceAndCLIChoicesThenTheFirstOther(t *testing.T) {
	m := func(id string) []ModelChoice { return []ModelChoice{{ID: id}} }
	choices := []Choice{
		{Provider: "ws1-a", Scope: ScopeWorkspace, Models: m("w")},
		{Provider: "u1-b", Scope: ScopeUser, Models: m("u")},
	}
	if d := DefaultOf(choices); d == nil || d.Provider != "ws1-a" {
		t.Fatalf("with only accounts, default = %+v, want the first", d)
	}
	choices = append(choices, Choice{Provider: "cli-codex", Scope: ScopeCLI, Models: m("default")}, Choice{Provider: "op", Scope: ScopeInstance, Models: m("x")})
	if d := DefaultOf(choices); d == nil || d.Provider != "cli-codex" {
		t.Fatalf("with a CLI and an operator model after the accounts, default = %+v, want the first of those", d)
	}
}

func TestReachIsTheSameDecisionAsTheModelList(t *testing.T) {
	ctx := context.Background()
	ready := func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
		out := make([]Choice, len(choices))
		for i, c := range choices {
			out[i] = c.With(func(ModelChoice) Verdict { return Ready })
		}
		return out, nil
	}
	const emptyGateway = `{"id":"gateway","kind":"openai-compatible","name":"Gateway","baseUrl":"https://gw.example.com/v1","apiKey":{"env":"GATEWAY_KEY"},"models":[]}`
	for _, c := range []struct {
		name      string
		operator  string
		cli       []CLIProvider
		readiness Readiness
		want      Reach
	}{
		{"nothing configured", ``, nil, nil, ReachNone},
		{"an operator provider with models", gatewayWithModels, nil, nil, ReachConnected},
		{"an operator provider with no models", emptyGateway, nil, nil, ReachNone},
		{"a CLI that is ready", emptyGateway, claudeChoice, ready, ReachConnected},
		{"OpenCode's free models", emptyGateway, openCodeFirst, readyVia(map[string]Via{"cli-opencode": ViaFreeModels, "cli-claude": "unready"}), ReachFreeModels},
		{"a CLI that needs a sign-in", emptyGateway, claudeChoice, cliNeedingSetup(ReasonCLINotConnected), ReachNone},
		{"a CLI with no readiness reader", emptyGateway, claudeChoice, nil, ReachNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			owner, ws := e.setup()
			if c.operator != "" || c.cli != nil {
				e.modelsFeed(c.operator, c.cli)
			}
			if c.readiness != nil {
				e.api.SetReadiness(c.readiness)
			}
			got, err := e.api.Reach(ctx, ws, owner.id)
			if err != nil || got != c.want {
				t.Fatalf("Reach = %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestReachSeesSharedAndOwnAccountsOfThatPersonOnly(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	if got, err := e.api.Reach(ctx, ws, member.id); err != nil || got != ReachNone {
		t.Fatalf("no account yet: %v %v", got, err)
	}
	srv := newCatalogueServer(t)
	team := decode[Account](t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))))
	expect(t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("providers/%d/listed-models", team.ID)), nil), http.StatusOK)
	if got, err := e.api.Reach(ctx, ws, member.id); err != nil || got != ReachConnected {
		t.Fatalf("a shared account with listed models: %v %v", got, err)
	}
	other := e.invite(owner, ws, "other@example.com", "member")
	if got, err := e.api.Reach(ctx, ws, other.id); err != nil || got != ReachConnected {
		t.Fatalf("the shared account is everyone's: %v %v", got, err)
	}
}

func TestReachCountsAPersonsOwnAccountForThemAlone(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	expect(t, member.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)), http.StatusCreated)
	if got, err := e.api.Reach(ctx, ws, member.id); err != nil || got != ReachConnected {
		t.Fatalf("their own account: %v %v", got, err)
	}
	if got, err := e.api.Reach(ctx, ws, owner.id); err != nil || got != ReachNone {
		t.Fatalf("another person's account is not the admin's: %v %v", got, err)
	}
}
