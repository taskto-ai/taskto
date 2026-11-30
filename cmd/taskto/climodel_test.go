package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
)

type revisionRuntime struct {
	mu       sync.Mutex
	revision int64
	model    string
	refused  int
}

func serveRevisionRuntime(t *testing.T, start int64) (*agentrt.Client, *revisionRuntime) {
	t.Helper()
	dir, err := os.MkdirTemp("", "tt-rev-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	rt := &revisionRuntime{revision: start}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /conversations/{id}/model", func(w http.ResponseWriter, r *http.Request) {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"provider": rt.model, "modelId": "default", "revision": rt.revision})
	})
	mux.HandleFunc("PUT /conversations/{id}/model", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Provider       string `json:"provider"`
			ExpectRevision *int64 `json:"expectRevision"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if body.ExpectRevision == nil || *body.ExpectRevision != rt.revision {
			rt.refused++
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "the conversation is on another model", "reason": "model_changed"})
			return
		}
		rt.revision++
		rt.model = body.Provider
		_ = json.NewEncoder(w).Encode(map[string]any{"provider": body.Provider, "modelId": "default", "revision": rt.revision})
	})
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return agentrt.New(socket), rt
}

func TestTheCLIFallbacksModelWriteCarriesTheRevisionItIsGivenAndEachWriteReturnsTheNext(t *testing.T) {
	c, rt := serveRevisionRuntime(t, 7)
	w := cliModelWriter(func(context.Context) (*agentrt.Client, error) { return c, nil })
	revision := int64(7)
	for _, cli := range []cliworker.CLI{cliworker.Codex, cliworker.Claude, cliworker.Codex} {
		next, err := w.Set(context.Background(), 1, "cli-"+string(cli), "default", revision)
		if err != nil {
			t.Fatalf("the switch to %s: %v", cli, err)
		}
		revision = next
	}
	if rt.refused != 0 || rt.revision != 10 || revision != 10 || rt.model != "cli-codex" {
		t.Fatalf("refused %d, revision %d (%d), model %q; want three accepted writes, revision 10 on cli-codex", rt.refused, rt.revision, revision, rt.model)
	}
}

func TestTheCLIFallbacksModelWriteIsRefusedOnARevisionAMentionHasPassed(t *testing.T) {
	c, rt := serveRevisionRuntime(t, 7)
	w := cliModelWriter(func(context.Context) (*agentrt.Client, error) { return c, nil })
	rt.revision = 8
	rt.model = "cli-claude"
	if _, err := w.Set(context.Background(), 1, "cli-codex", "default", 7); !errors.Is(err, cliaccounts.ErrModelChanged) {
		t.Fatalf("a write on revision 7 after a mention made it 8: err = %v, want ErrModelChanged", err)
	}
	if rt.model != "cli-claude" || rt.revision != 8 {
		t.Fatalf("the mention's model was overwritten: %q at revision %d", rt.model, rt.revision)
	}
	if got, err := w.Revision(context.Background(), 1); err != nil || got != 8 {
		t.Fatalf("revision = %d, %v; want 8", got, err)
	}
}
