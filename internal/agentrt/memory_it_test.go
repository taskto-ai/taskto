//go:build unix

package agentrt

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAReplyNeverFailsForNotesTheServerDoesNotGive(t *testing.T) {
	dir, err := os.MkdirTemp("", "tt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "tools.sock")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	const notes = `{"text":"<saved_notes>Prefers tables</saved_notes>"}`
	gives := func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, notes) }
	var how atomic.Pointer[http.HandlerFunc]
	var asked atomic.Int64
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/memory" {
			t.Errorf("the sidecar asked for %s %s", r.Method, r.URL.Path)
			return
		}
		asked.Add(1)
		(*how.Load())(w, r)
	})}
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
	s := startSidecar(t, ToolsEnv+"="+socket)
	reads := func(t *testing.T, h http.HandlerFunc, minAsked int64) string {
		t.Helper()
		ctx := ctxFor(t)
		how.Store(&h)
		asked.Store(0)
		conv, err := s.client.CreateConversation(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, content := range []string{"hello", "context"} {
			sub, err := s.client.Submit(ctx, conv, Input{Content: content, Capability: "ttc1.41.mac", Memory: new(true)})
			if err != nil {
				t.Fatal(err)
			}
			if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
				t.Fatalf("the reply = %+v, %v; want done", settled, err)
			}
		}
		if n := asked.Load(); n < minAsked {
			t.Fatalf("the notes were asked for %d times: the test proves nothing", n)
		}
		return lastAssistant(t, s.client, conv)
	}
	if got := reads(t, gives, 2); !strings.Contains(got, "Prefers tables") {
		t.Fatalf("a server that gives the notes: the model read %q", got)
	}
	without := func(t *testing.T, got string) {
		t.Helper()
		if strings.Contains(got, "Prefers tables") || !strings.Contains(got, "hello") {
			t.Errorf("the model read %q", got)
		}
	}
	for name, h := range map[string]http.HandlerFunc{
		"refuses": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, notes)
		},
		"never answers": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"hangs up": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "900")
			_, _ = io.WriteString(w, notes)
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) { without(t, reads(t, h, 2)) })
	}
	_ = server.Close()
	t.Run("is gone", func(t *testing.T) { without(t, reads(t, gives, 0)) })
}
