//go:build unix

package agentrt

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type heldTools struct {
	mu      sync.Mutex
	calls   []string
	holdOne map[string]bool
	arrived chan string
}

func (h *heldTools) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	tool := strings.TrimPrefix(r.URL.Path, "/tools/")
	h.mu.Lock()
	h.calls = append(h.calls, tool+" "+string(body))
	hold := h.holdOne[tool]
	delete(h.holdOne, tool)
	h.mu.Unlock()
	if hold {
		h.arrived <- tool
		<-r.Context().Done()
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (h *heldTools) seen() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls)
}

func (h *heldTools) count(tool string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, call := range h.calls {
		if strings.HasPrefix(call, tool+" ") {
			n++
		}
	}
	return n
}

func TestAnInterruptedServerToolIsRunAgainOnlyWhenItIsReadOnly(t *testing.T) {
	cases := []struct {
		tool      string
		args      string
		calls     int
		wantAfter func(t *testing.T, answer string)
	}{
		{
			tool:  "list_spaces",
			args:  `{}`,
			calls: 2,
			wantAfter: func(t *testing.T, answer string) {
				if answer != `finished list_spaces: {"ok":true}` {
					t.Fatalf("a read-only call was not run again: %q", answer)
				}
			},
		},
		{
			tool:  "write_doc",
			args:  `{"space_id":1,"path":"a.md","content":"x"}`,
			calls: 1,
			wantAfter: func(t *testing.T, answer string) {
				if !strings.HasPrefix(answer, "finished write_doc:") || !strings.Contains(answer, "was interrupted") {
					t.Fatalf("an interrupted write was not handed to the model as interrupted: %q", answer)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "taskto-tools-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			path := filepath.Join(dir, "tools.sock")
			ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", path)
			if err != nil {
				t.Fatal(err)
			}
			fake := &heldTools{holdOne: map[string]bool{tc.tool: true}, arrived: make(chan string, 1)}
			srv := &http.Server{Handler: fake, ReadHeaderTimeout: 10 * time.Second}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })

			s := startSidecar(t, ToolsEnv+"="+path)
			ctx := ctxFor(t)
			conv, err := s.client.CreateConversation(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sub, err := s.client.Submit(ctx, conv, Input{Content: "tool:" + tc.tool + " " + tc.args, Capability: "ttc1.7.first"})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-fake.arrived:
			case <-time.After(15 * time.Second):
				t.Fatal("the call never reached the tools socket")
			}

			s.kill()
			s.start()

			settled, err := s.client.Wait(ctx, sub)
			if err != nil || settled.Status != "done" {
				t.Fatalf("after restart: wait = %+v, %v; want done", settled, err)
			}
			tc.wantAfter(t, lastAssistant(t, s.client, conv))
			if got := fake.count(tc.tool); got != tc.calls {
				t.Fatalf("%s reached the server %d times, want %d: %q", tc.tool, got, tc.calls, fake.seen())
			}

			next, err := s.client.Submit(ctx, conv, Input{Content: "tool:" + tc.tool + " " + tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if settled, err := s.client.Wait(ctx, next); err != nil || settled.Status != "done" {
				t.Fatalf("a new identical call: wait = %+v, %v; want done", settled, err)
			}
			if got := lastAssistant(t, s.client, conv); got != "finished "+tc.tool+`: {"ok":true}` {
				t.Fatalf("a new identical call after the restart: %q", got)
			}
			if got := fake.count(tc.tool); got != tc.calls+1 {
				t.Fatalf("%s reached the server %d times, want %d", tc.tool, got, tc.calls+1)
			}
		})
	}
}
