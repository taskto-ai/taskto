//go:build unix

package agentrt

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const approvalID = "ta_00000000000000000000000000000001"

const approvalQuestion = `{"error":"the owner must approve this call","code":"agent_tool_approval","params":{"id":"` + approvalID + `","class":"write"}}`

type approvingTools struct {
	mu     sync.Mutex
	states []string
	repeat func() (int, string)
	posts  int
	polls  int
	ran    int
}

func (a *approvingTools) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasPrefix(r.URL.Path, "/approvals/") {
		a.polls++
		state := "pending"
		if len(a.states) > 0 {
			state, a.states = a.states[0], a.states[1:]
		}
		_, _ = io.WriteString(w, `{"state":"`+state+`"}`)
		return
	}
	a.posts++
	if a.posts == 1 {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, approvalQuestion)
		return
	}
	code, body := a.repeat()
	if code == http.StatusOK {
		a.ran++
	}
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

func (a *approvingTools) counts() (posts, polls, ran int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.posts, a.polls, a.ran
}

func (a *approvingTools) waitForPolls(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, polls, _ := a.counts(); polls >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the sidecar polled fewer than %d times", n)
}

func TestTheSidecarWrapperNeverRunsACallTheServerRefused(t *testing.T) {
	const call = `tool:write_doc {"space_id":1,"path":"a.md","content":"x"}`
	refusedAgain := func() (int, string) {
		return http.StatusForbidden, `{"error":"the owner did not approve","code":"agent_tool_approval_refused"}`
	}
	neverRepeated := func() (int, string) {
		t.Error("the call was repeated although the server never allowed it")
		return http.StatusInternalServerError, `{"error":"repeated"}`
	}
	cases := []struct {
		name   string
		states []string
		repeat func() (int, string)
		answer string
		posts  int
		ran    int
	}{
		{
			name:   "allowed runs the call exactly once",
			states: []string{"pending", "allowed"},
			repeat: func() (int, string) { return http.StatusOK, `{"ok":true}` },
			answer: `finished write_doc: {"ok":true}`,
			posts:  2,
			ran:    1,
		},
		{
			name:   "denied ends with the server's own refusal",
			states: []string{"denied"},
			repeat: refusedAgain,
			answer: "finished write_doc: error: the owner did not approve",
			posts:  2,
		},
		{
			name:   "expired ends with the first refusal and asks nothing more",
			states: []string{"expired"},
			repeat: neverRepeated,
			answer: "finished write_doc: error: the owner must approve this call",
			posts:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &approvingTools{states: tc.states, repeat: tc.repeat}
			s := startSidecar(t, ToolsEnv+"="+serveApprovals(t, fake), "TASKTO_AGENT_TEST_APPROVAL_POLL_MS=50")
			ctx := ctxFor(t)
			conv, err := s.client.CreateConversation(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sub, err := s.client.Submit(ctx, conv, Input{Content: call, Capability: "ttc1.7.first"})
			if err != nil {
				t.Fatal(err)
			}
			if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
				t.Fatalf("wait = %+v, %v; want done", settled, err)
			}
			if got := lastAssistant(t, s.client, conv); got != tc.answer {
				t.Fatalf("the model was told %q, want %q", got, tc.answer)
			}
			if posts, _, ran := fake.counts(); posts != tc.posts || ran != tc.ran {
				t.Fatalf("%d calls reached the server and %d ran, want %d and %d", posts, ran, tc.posts, tc.ran)
			}
		})
	}

	t.Run("a stopped turn polls no more and runs nothing", func(t *testing.T) {
		fake := &approvingTools{repeat: neverRepeated}
		s := startSidecar(t, ToolsEnv+"="+serveApprovals(t, fake), "TASKTO_AGENT_TEST_APPROVAL_POLL_MS=50")
		ctx := ctxFor(t)
		conv, err := s.client.CreateConversation(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sub, err := s.client.Submit(ctx, conv, Input{Content: call, Capability: "ttc1.7.first"})
		if err != nil {
			t.Fatal(err)
		}
		fake.waitForPolls(t, 2)
		if err := s.client.Abort(ctx, conv); err != nil {
			t.Fatal(err)
		}
		waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if settled, err := s.client.Wait(waitCtx, sub); err != nil || settled.Status != "unanswered" {
			t.Fatalf("the waiting turn = %+v, %v; want unanswered at once", settled, err)
		}
		_, stopped, _ := fake.counts()
		time.Sleep(400 * time.Millisecond)
		if posts, polls, ran := fake.counts(); polls > stopped+1 || posts != 1 || ran != 0 {
			t.Fatalf("after the stop: %d calls, %d polls (was %d), %d ran", posts, polls, stopped, ran)
		}
	})

	t.Run("a server that goes away ends the wait with the first refusal and runs nothing", func(t *testing.T) {
		fake := &approvingTools{repeat: neverRepeated}
		path, srv := serveApprovalsAt(t, fake)
		s := startSidecar(t, ToolsEnv+"="+path, "TASKTO_AGENT_TEST_APPROVAL_POLL_MS=50")
		ctx := ctxFor(t)
		conv, err := s.client.CreateConversation(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sub, err := s.client.Submit(ctx, conv, Input{Content: call, Capability: "ttc1.7.first"})
		if err != nil {
			t.Fatal(err)
		}
		fake.waitForPolls(t, 1)
		_ = srv.Close()
		if settled, err := s.client.Wait(ctx, sub); err != nil || settled.Status != "done" {
			t.Fatalf("wait = %+v, %v; want done", settled, err)
		}
		if got := lastAssistant(t, s.client, conv); got != "finished write_doc: error: the owner must approve this call" {
			t.Fatalf("the model was told %q", got)
		}
		if posts, _, ran := fake.counts(); posts != 1 || ran != 0 {
			t.Fatalf("%d calls reached the server and %d ran", posts, ran)
		}
	})
}

func serveApprovals(t *testing.T, fake *approvingTools) string {
	t.Helper()
	path, _ := serveApprovalsAt(t, fake)
	return path
}

func serveApprovalsAt(t *testing.T, fake *approvingTools) (string, *http.Server) {
	t.Helper()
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
	srv := &http.Server{Handler: fake, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path, srv
}
