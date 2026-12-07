package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func imagesOf(models []ModelChoice) map[string]bool {
	out := map[string]bool{}
	for _, m := range models {
		out[m.ID] = m.Images
	}
	return out
}

func TestAnAccountsModelsSayWhetherTheyTakeImages(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	rec := owner.do(http.MethodPost, wsPath(ws, "providers"), map[string]any{
		"name": "gateway", "base_url": remoteURL, "api_key": testKey,
		"models": []map[string]any{{"id": "text"}, {"id": "vision", "images": true}},
	})
	expect(t, rec, http.StatusCreated)
	acct := decode[Account](t, rec)

	raw, err := os.ReadFile(e.feed.Path())
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Providers []struct {
			ID     string
			Models []map[string]any
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	for _, p := range file.Providers {
		if p.ID != acct.Provider {
			continue
		}
		if _, set := p.Models[0]["images"]; set || p.Models[1]["images"] != true {
			t.Fatalf("the agent runtime's file says %v", p.Models)
		}
	}

	rec = owner.do(http.MethodGet, wsPath(ws, "providers"), nil)
	expect(t, rec, http.StatusOK)
	var list struct{ Providers []Choice }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, c := range list.Providers {
		if c.Provider == acct.Provider {
			if got := imagesOf(c.Models); got["text"] || !got["vision"] {
				t.Fatalf("the model list says %v", got)
			}
			return
		}
	}
	t.Fatal("the account is not in the model list")
}

func TestTheOperatorsModelsAndListedModelsSayTheSame(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "operator.json")
	content := `{"providers":[{"id":"o","kind":"openai-compatible","name":"O","baseUrl":"https://a.example.com/v1","models":[{"id":"v","images":true},{"id":"t"}]}]}`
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
	if got := imagesOf(feed.Instance()[0].Models); !got["v"] || got["t"] {
		t.Fatalf("operator models = %v", got)
	}

	listed := listedModels([]json.RawMessage{
		json.RawMessage(`{"id":"or/vision","architecture":{"input_modalities":["text","image"]}}`),
		json.RawMessage(`{"id":"or/text","architecture":{"input_modalities":["text"]}}`),
		json.RawMessage(`{"id":"plain"}`),
	})
	by := map[string]bool{}
	for _, m := range listed {
		by[m.ID] = m.Images
	}
	if !by["or/vision"] || by["or/text"] || by["plain"] || strings.Contains(string(mustJSON(t, listed[0])), "images") {
		t.Fatalf("listed images = %v", by)
	}
	if kept := withListed(nil, listed); !imagesOf(modelChoices(kept))["or/vision"] {
		t.Fatalf("a listed model's images flag was lost: %+v", kept)
	}
}

func modelChoices(models []Model) []ModelChoice {
	out := make([]ModelChoice, len(models))
	for i, m := range models {
		out[i] = ModelChoice{ID: m.ID, Images: m.Images}
	}
	return out
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
