package providers

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func containsFields(t *testing.T, path string, got, want any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			t.Fatalf("%s: got %v, want an object", path, got)
		}
		for k, v := range w {
			gv, present := g[k]
			if !present {
				t.Fatalf("%s: field %q is gone from %v", path, k, g)
			}
			containsFields(t, path+"."+k, gv, v)
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			t.Fatalf("%s: got %v, want %d entries", path, got, len(w))
		}
		for i := range w {
			containsFields(t, fmt.Sprintf("%s[%d]", path, i), g[i], w[i])
		}
	default:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %v, want %v", path, got, want)
		}
	}
}

func (e *env) modelsFeed(operator string, cli []CLIProvider) {
	e.t.Helper()
	dir := e.t.TempDir()
	file := ""
	if operator != "" {
		file = filepath.Join(dir, "providers.json")
		if err := os.WriteFile(file, []byte(`{"providers":[`+operator+`]}`), 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
	feed, err := NewFeed(e.store, FeedConfig{Dir: filepath.Join(dir, "agent"), OperatorFile: file, CLI: cli})
	if err != nil {
		e.t.Fatal(err)
	}
	e.api.feed = feed
}

func TestTheModelListKeepsEveryChoiceAndFieldItOffersToday(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	srv := newCatalogueServer(t)
	e.modelsFeed(
		`{"id":"gateway","kind":"openai-compatible","name":"Gateway","baseUrl":"https://gw.example.com/v1","apiKey":{"env":"GATEWAY_KEY"},"models":[{"id":"m1"},{"id":"m2","name":"Second","reasoning":true}]}`,
		[]CLIProvider{{CLI: "claude", Name: "Claude Code", Models: []ModelChoice{{ID: "default", Name: "Claude Code (its default model)"}}}},
	)
	team := decode[Account](t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))))
	expect(t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("providers/%d/listed-models", team.ID)), nil), http.StatusOK)
	mine := decode[Account](t, member.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)))

	rec := member.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	got := decode[map[string]any](t, rec)

	want := map[string]any{"providers": []any{
		map[string]any{"provider": "gateway", "name": "Gateway", "scope": "instance", "models": []any{
			map[string]any{"id": "m1", "name": "m1"},
			map[string]any{"id": "m2", "name": "Second", "reasoning": true},
		}},
		map[string]any{"provider": "cli-claude", "name": "Claude Code", "scope": "cli", "models": []any{
			map[string]any{"id": "default", "name": "Claude Code (its default model)"},
		}},
		map[string]any{"provider": team.Provider, "name": "team", "scope": "workspace", "account": float64(team.ID),
			"models": []any{
				map[string]any{"id": "model-a", "name": "model-a"},
				map[string]any{"id": "model-b", "name": "Model B", "context_window": float64(32768), "reasoning": true},
			},
			"listed": []any{
				map[string]any{"id": "alpha/small", "name": "alpha/small"},
				map[string]any{"id": "odd/fields", "name": "odd/fields"},
				map[string]any{"id": "zeta/big", "name": "Zeta: Big", "context_window": float64(200000)},
			},
		},
		map[string]any{"provider": mine.Provider, "name": "mine", "scope": "user", "account": float64(mine.ID), "models": []any{
			map[string]any{"id": "model-a", "name": "model-a"},
			map[string]any{"id": "model-b", "name": "Model B", "context_window": float64(32768), "reasoning": true},
		}},
	}}
	containsFields(t, "models", got, want)
}

func TestTheModelListShowsAMemberOnlyTheirOwnPersonalAccounts(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	expect(t, owner.do(http.MethodPost, "/api/me/providers", account("owners-own", localURL, nil)), http.StatusCreated)
	expect(t, member.do(http.MethodPost, "/api/me/providers", account("members-own", localURL, nil)), http.StatusCreated)

	for who, c := range map[string]*client{"owner": owner, "member": member} {
		rec := c.do(http.MethodGet, wsPath(ws, "models"), nil)
		expect(t, rec, http.StatusOK)
		var personal []string
		for _, choice := range decode[struct{ Providers []Choice }](t, rec).Providers {
			if choice.Scope == ScopeUser {
				personal = append(personal, choice.Name)
			}
		}
		want := map[string]string{"owner": "owners-own", "member": "members-own"}[who]
		if len(personal) != 1 || personal[0] != want {
			t.Fatalf("%s sees personal accounts %v, want only %q", who, personal, want)
		}
	}
}
