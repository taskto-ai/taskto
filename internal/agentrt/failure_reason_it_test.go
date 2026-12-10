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

func firstFailureOp(t *testing.T, status int, said string) (string, string) {
	t.Helper()
	s := startSidecar(t, "TASKTO_AGENT_PROVIDERS="+failingProvider(t, status, said))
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
			t.Fatalf("the watch ended before the failure was settled: %v", err)
		}
		if ev.Type != "ops" {
			continue
		}
		ops := string(ev.Ops)
		if strings.Contains(ops, `"runFailure"`) {
			return "runFailure", ops
		}
		if strings.Contains(ops, `"retry"`) {
			return "retry", ops
		}
	}
}

func TestTheSidecarRetriesAndGivesUpOnTheProvidersRawTextAsItDidBefore(t *testing.T) {
	cases := []struct {
		name   string
		status int
		said   string
		want   string
	}{
		{"a 429 that says it is too busy", http.StatusTooManyRequests, "slow down", "retry"},
		{"a refusal that names server_busy in a URL", http.StatusUnauthorized, "upstream refused, see https://upstream.example/errors/server_busy", "retry"},
		{"a refusal that labels a 429", http.StatusUnauthorized, "upstream reported status:429 from ollama:9", "retry"},
		{"a 429 that names billing in a URL", http.StatusTooManyRequests, "upstream reported status 429, see https://upstream.example/billing", "runFailure"},
		{"a refusal with nothing transient in it", http.StatusUnauthorized, "upstream said no, see ollama:9", "runFailure"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ops := firstFailureOp(t, c.status, c.said)
			if got != c.want {
				t.Fatalf("the first failure op is %s, want %s: %s", got, c.want, ops)
			}
		})
	}
}

func TestTheSidecarStoresTheProvidersTextUnchanged(t *testing.T) {
	said := "upstream said no, see https://upstream.example/billing and ollama:9 at 10.1.2.3"
	s := startSidecar(t, "TASKTO_AGENT_PROVIDERS="+failingProvider(t, http.StatusUnauthorized, said))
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
			Model []map[string]any `json:"model"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	for _, entry := range page.Entries {
		for _, m := range entry.Model {
			stored, _ := m["errorMessage"].(string)
			if m["role"] != "assistant" || stored == "" {
				continue
			}
			for _, kept := range []string{"https://upstream.example/billing", "ollama:9", "10.1.2.3"} {
				if !strings.Contains(stored, kept) {
					t.Fatalf("the stored text lost %q: %s", kept, stored)
				}
			}
			if strings.Contains(stored, "[redacted]") {
				t.Fatalf("the sidecar redacted the stored text: %s", stored)
			}
			if _, carried := m["failureReason"]; carried {
				t.Fatalf("the sidecar stored a reason the server works out itself: %s", raw)
			}
			return
		}
	}
	t.Fatalf("no failed assistant reply in %s", raw)
}
