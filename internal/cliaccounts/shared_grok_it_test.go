//go:build unix

package cliaccounts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

const grokAnswer = "synthetic-answer"

type grokProvider struct {
	*httptest.Server
	mu    sync.Mutex
	paths []string
	wrong []string
}

func newGrokProvider(t *testing.T) *grokProvider {
	t.Helper()
	p := &grokProvider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		p.mu.Lock()
		p.paths = append(p.paths, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+sharedKey {
			p.wrong = append(p.wrong, r.URL.Path)
		}
		p.mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"grok-build","object":"model","created":1,"owned_by":"xai"}]}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, grokChatStream(t))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func grokChatStream(t *testing.T) string {
	t.Helper()
	chunk := func(choice, usage any) map[string]any {
		return map[string]any{"id": "c1", "object": "chat.completion.chunk", "created": 1, "model": "grok-build", "choices": []any{choice}, "usage": usage}
	}
	return sse(t,
		chunk(map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": grokAnswer}, "finish_reason": nil}, nil),
		chunk(map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}, map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5}),
	) + "data: [DONE]\n\n"
}

func sse(t *testing.T, events ...map[string]any) string {
	t.Helper()
	var b strings.Builder
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("data: " + string(raw) + "\n\n")
	}
	return b.String()
}

func TestRealGrokOnASharedAccount(t *testing.T) {
	bin := os.Getenv("TASKTO_GROK_IT_BIN")
	if bin == "" {
		t.Skip("set TASKTO_GROK_IT_BIN to the pinned Grok Build to run it against a provider on loopback")
	}
	e := newTurnEnvWith(t, func(c *cliworker.Config) {
		c.Bins[cliworker.Grok] = bin
		c.TurnTimeout = 45 * time.Second
	})
	p := newGrokProvider(t)
	e.owner.addShared(e.ws, cliworker.Grok, p.URL)
	d := done(e.turn(e.conversation(e.other), turnBody{Turn: "real-grok", CLI: "grok", Model: "default", Prompt: "hello"}))
	p.mu.Lock()
	defer p.mu.Unlock()
	t.Logf("the provider saw %v", p.paths)
	if d.Status != cliworker.StatusOK || d.Text != grokAnswer {
		t.Errorf("turn = %+v", d)
	}
	if !slices.Contains(p.paths, "POST /v1/chat/completions") {
		t.Error("no model call reached the shared account's provider")
	}
	if len(p.wrong) != 0 {
		t.Errorf("calls without the shared account's key: %v", p.wrong)
	}
}
