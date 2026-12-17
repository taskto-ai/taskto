package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
)

type allowAll struct{}

func (allowAll) Recheck(context.Context) error { return nil }

type jobRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (j *jobRecorder) Call(_ context.Context, _, _, _ int64, name string, _ json.RawMessage, approval string) (any, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls = append(j.calls, name+":"+approval)
	return map[string]string{"ok": "yes"}, nil
}

func (j *jobRecorder) seen() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.calls...)
}

func (w *world) jobCall(c Caller, name string, ctx context.Context) error {
	_, err := w.tools.Call(ctx, c, name, json.RawMessage(`{"command":"make build","job":1}`))
	return err
}

func TestJobToolsRunOnlyOnAComputersTurnAndMutatingOnesOnlyWithTheOwnersAllowance(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	computer := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv, OnComputer: true}
	allowed := computer
	allowed.Last = allowAll{}
	var refusal *Refusal
	if err := w.jobCall(allowed, "start_job", ctx); !errors.As(err, &refusal) || refusal.Status != http.StatusConflict {
		t.Fatalf("with jobs off: %v", err)
	}
	rec := &jobRecorder{}
	w.tools.o.Jobs = rec
	for _, name := range []string{"start_job", "stop_job", "wait_for_job"} {
		if err := w.jobCall(computer, name, ctx); !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden {
			t.Errorf("%s with no allowance: %v", name, err)
		}
	}
	for name, caller := range map[string]Caller{
		"the server's own turn": {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Last: allowAll{}},
		"an access token":       {Workspace: w.one, User: w.alice, Token: "t", Conversation: w.aliceConv, OnComputer: true, Last: allowAll{}},
		"no conversation":       {Workspace: w.one, User: w.alice, OnComputer: true, Last: allowAll{}},
	} {
		for tool := range jobTools {
			if err := w.jobCall(caller, tool, ctx); err == nil {
				t.Errorf("%s ran %s", name, tool)
			}
		}
	}
	if seen := rec.seen(); len(seen) != 0 {
		t.Fatalf("a call got past: %v", seen)
	}
	for _, name := range []string{"list_jobs", "read_job"} {
		if err := w.jobCall(computer, name, ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := w.jobCall(allowed, "start_job", ctx); err != nil {
		t.Fatalf("an allowed start: %v", err)
	}
}

func TestJobToolsPassTheApprovalOfTheCallToTheStart(t *testing.T) {
	w := newWorld(t)
	rec := &jobRecorder{}
	w.tools.o.Jobs = rec
	caller := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv, OnComputer: true, Last: allowAll{}}
	ctx := WithApproval(context.Background(), "approval-1")
	for _, name := range []string{"start_job", "list_jobs", "read_job", "stop_job", "wait_for_job"} {
		if err := w.jobCall(caller, name, ctx); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	want := []string{"start_job:approval-1", "list_jobs:approval-1", "read_job:approval-1", "stop_job:approval-1", "wait_for_job:approval-1"}
	seen := rec.seen()
	if len(seen) != len(want) {
		t.Fatalf("calls = %v", seen)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("call %d = %s, want %s", i, seen[i], want[i])
		}
	}
}

func TestOnlyTheReadingJobToolsAreReadOnly(t *testing.T) {
	read := map[string]bool{}
	for _, d := range Definitions() {
		read[d.Name] = d.ReadOnly
		if _, ok := jobTools[d.Name]; ok && !d.OnComputers() {
			t.Errorf("%s is not offered on computers", d.Name)
		}
	}
	for name, want := range jobTools {
		if got, ok := read[name]; !ok || got != want {
			t.Errorf("%s: read_only = %v (defined %v), want %v", name, got, ok, want)
		}
	}
}
