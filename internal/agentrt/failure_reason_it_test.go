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

func failingProvider(t *testing.T, status int, said string) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(mustJSON(map[string]any{"error": map[string]any{"message": said}})))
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
	return path
}

func TestAFailedReplyIsStoredWithItsStatusReasonAndNoProviderAddress(t *testing.T) {
	path := failingProvider(t, http.StatusUnauthorized,
		"upstream from ollama:9 via dial tcp retry:11434 billing at https://ollama.example/v1/billing")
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
			if m.FailureReason != "sign_in" {
				t.Fatalf("the stored reply carries reason %q, want sign_in: %s", m.FailureReason, raw)
			}
			for _, leaked := range []string{"ollama", "11434", "retry:", "/v1/billing"} {
				if strings.Contains(m.ErrorMessage, leaked) {
					t.Fatalf("the stored reply keeps %q: %s", leaked, m.ErrorMessage)
				}
			}
			return
		}
	}
	t.Fatalf("no failed assistant reply in %s", raw)
}

func TestAReplyWhoseDiagnosticNamesAStatusLabelIsStillRetried(t *testing.T) {
	path := failingProvider(t, http.StatusUnauthorized, "upstream reported status:429 from ollama:9")
	s := startSidecar(t, "TASKTO_AGENT_PROVIDERS="+path)
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversationOn(ctx, ModelRef{Provider: "open", ModelID: "m"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.client.Watch(ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := s.client.Submit(ctx, conv, Input{Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	for {
		ev, err := w.Next()
		if err != nil {
			t.Fatalf("the watch ended before a retry was scheduled: %v", err)
		}
		if ev.Type != "ops" {
			continue
		}
		ops := string(ev.Ops)
		if strings.Contains(ops, `"runFailure"`) {
			t.Fatalf("the run failed with no retry: %s", ops)
		}
		if strings.Contains(ops, `"retry"`) {
			if strings.Contains(ops, "status:429") || strings.Contains(ops, "ollama") {
				t.Fatalf("the retry's error keeps the label or host: %s", ops)
			}
			return
		}
	}
}
