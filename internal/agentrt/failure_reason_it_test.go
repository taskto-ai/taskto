package agentrt

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAFailedReplyIsStoredWithItsReasonAndNoProviderAddress(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream HTTP_STATUS:429 from ollama:9 via dial tcp retry:11434"}}`))
	}))
	t.Cleanup(upstream.Close)
	config := map[string]any{"providers": []any{
		map[string]any{"id": "script", "kind": "script"},
		map[string]any{
			"id": "open", "kind": "openai-compatible", "baseUrl": upstream.URL + "/v1",
			"models": []any{map[string]any{"id": "m"}},
		},
	}}
	path := filepath.Join(t.TempDir(), "providers.json")
	if err := os.WriteFile(path, []byte(mustJSON(config)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startSidecar(t, "TASKTO_AGENT_PROVIDERS="+path)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversationOn(ctx, ModelRef{Provider: "open", ModelID: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if settled := ask(t, s.client, conv, "hello"); settled.Status != "unanswered" {
		t.Fatalf("%+v; want unanswered", settled)
	}
	raw, err := s.client.Entries(ctx, conv, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Entries []struct {
			Model []struct {
				Role          string `json:"role"`
				ErrorMessage  string `json:"errorMessage"`
				FailureReason string `json:"failureReason"`
			} `json:"model"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		for _, m := range entry.Model {
			if m.Role != "assistant" {
				continue
			}
			if m.FailureReason != "limit" {
				t.Fatalf("the stored reply carries reason %q, want limit: %s", m.FailureReason, raw)
			}
			for _, leaked := range []string{"ollama", "11434", "HTTP_STATUS", "retry:"} {
				if strings.Contains(m.ErrorMessage, leaked) {
					t.Fatalf("the stored reply keeps %q: %s", leaked, m.ErrorMessage)
				}
			}
			return
		}
	}
	t.Fatalf("no failed assistant reply in %s", raw)
}
