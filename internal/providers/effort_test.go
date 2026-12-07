package providers

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func effortOf(t *testing.T, models []ModelChoice) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range models {
		out[m.ID] = m.Effort
	}
	return out
}

func TestTheModelListOffersEffortOnlyForAReasoningModelWhoseProviderAllowsIt(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	for name, compat := range map[string]any{
		"plain":   nil,
		"allowed": map[string]any{"supportsReasoningEffort": true},
		"refused": map[string]any{"supportsReasoningEffort": false},
	} {
		body := account(name, localURL, nil)
		if compat != nil {
			body["compat"] = compat
		}
		expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), body), http.StatusCreated)
	}

	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	got := map[string]map[string]bool{}
	for _, c := range decode[struct{ Providers []Choice }](t, rec).Providers {
		if c.Scope == ScopeWorkspace {
			got[c.Name] = effortOf(t, c.Models)
		}
	}
	for name, want := range map[string]bool{"plain": false, "allowed": true, "refused": false} {
		models, ok := got[name]
		if !ok {
			t.Fatalf("no provider %q in %+v", name, got)
		}
		if models["model-b"] != want || models["model-a"] {
			t.Errorf("%s: effort by model = %+v, want model-b %v and model-a false", name, models, want)
		}
	}
}

func TestTheOperatorsProvidersOfferEffortByTheSameRule(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "operator.json")
	content := `{"providers":[` +
		`{"id":"yes","kind":"openai-compatible","name":"Yes","baseUrl":"https://a.example.com/v1","compat":{"supportsReasoningEffort":true},"models":[{"id":"r","reasoning":true},{"id":"n"}]},` +
		`{"id":"no","kind":"openai-compatible","name":"No","baseUrl":"https://b.example.com/v1","models":[{"id":"r","reasoning":true}]},` +
		`{"id":"s","kind":"script","name":"Scripted"}]}`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	feed, err := NewFeed(e.store, FeedConfig{Dir: filepath.Join(dir, "agent"), OperatorFile: file})
	if err != nil {
		t.Fatal(err)
	}
	if err := feed.Write(context.Background()); err != nil {
		t.Fatal(err)
	}
	by := map[string]map[string]bool{}
	for _, c := range feed.Instance() {
		by[c.Provider] = effortOf(t, c.Models)
	}
	if !by["yes"]["r"] || by["yes"]["n"] || by["no"]["r"] || !by["s"]["script-1"] {
		t.Fatalf("effort by provider = %+v", by)
	}
}
