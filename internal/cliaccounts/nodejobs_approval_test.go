//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"taskto.ai/taskto/internal/agentpolicy"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/serverkey"
)

type startRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (s *startRecorder) Call(_ context.Context, _, _, _ int64, name string, args json.RawMessage, approval string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, name+":"+approval+":"+string(args))
	return map[string]string{"ok": "yes"}, nil
}

func (s *startRecorder) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (c *computerTools) withJobs(t *testing.T) *startRecorder {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spaces := access.New(c.db, nil)
	rec := &startRecorder{}
	tools := agenttools.New(agenttools.Options{
		DB: c.db, Key: key, Access: spaces, Boards: boards.New(c.db, spaces), Apps: apps.New(c.db, spaces), Jobs: rec, Policy: agentpolicy.New(c.db),
		Knowledge: knowledge.New(filepath.Join(t.TempDir(), "data"), knowledge.Options{}),
	})
	c.mcp = mcpserver.ForNodes("test", tools)
	return rec
}

func toolCall(name string, arguments map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": name, "arguments": arguments}})
	return string(b)
}

func TestABackgroundJobNeverStartsWithoutTheOwnersAllowanceOfItsExactCommand(t *testing.T) {
	c := newComputerTools(t)
	rec := c.withJobs(t)
	admit := c.admit(c.token, c.n.id)
	call := toolCall("start_job", map[string]any{"command": "make build && make test", "hours": 6, "wait": true})
	id := c.ask(admit, call)
	if rec.count() != 0 {
		t.Fatal("the job started before the owner answered")
	}
	var summary string
	if err := c.db.QueryRow(`SELECT summary FROM node_tool_approvals WHERE id = ?`, id).Scan(&summary); err != nil || !strings.Contains(summary, "make build && make test") {
		t.Fatalf("the owner is shown %q (%v), not the exact command", summary, err)
	}
	if c.runWith(admit, call, id) || rec.count() != 0 {
		t.Fatal("a question nobody allowed ran")
	}
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	other := toolCall("start_job", map[string]any{"command": "rm -rf ~", "hours": 6, "wait": true})
	if c.runWith(admit, other, id) || rec.count() != 0 {
		t.Fatal("an allowance of one command started another")
	}
	if !c.runWith(admit, call, id) || rec.count() != 1 {
		t.Fatalf("the allowed command did not start: %d", rec.count())
	}
	if !strings.HasPrefix(rec.calls[0], "start_job:"+id+":") {
		t.Fatalf("the start did not carry its allowance: %v", rec.calls)
	}
	if c.runWith(admit, call, id) || rec.count() != 1 {
		t.Fatal("one allowance started two jobs")
	}
}

func TestAJobStopAndAWaitAskTheOwnerToo(t *testing.T) {
	for _, tool := range []string{"stop_job", "wait_for_job"} {
		c := newComputerTools(t)
		rec := c.withJobs(t)
		admit := c.admit(c.token, c.n.id)
		call := toolCall(tool, map[string]any{"job": 3})
		id := c.ask(admit, call)
		if rec.count() != 0 {
			t.Fatalf("%s ran before the owner answered", tool)
		}
		if err := c.answer(id, false); err != nil || c.runWith(admit, call, id) || rec.count() != 0 {
			t.Fatalf("%s ran after the owner denied it", tool)
		}
	}
}

func TestReadingJobsNeedsNoAllowanceAndAllowAllStartsWithNone(t *testing.T) {
	c := newComputerTools(t)
	rec := c.withJobs(t)
	admit := c.admit(c.token, c.n.id)
	if r := c.post(admit, toolCall("list_jobs", map[string]any{})); !ran(r) || rec.count() != 1 {
		t.Fatalf("list_jobs: %d %s", r.Code, r.Body)
	}
	c.allowAll()
	if r := c.post(admit, toolCall("start_job", map[string]any{"command": "ls"})); !ran(r) || rec.count() != 2 {
		t.Fatalf("start_job under allow all: %d %s", r.Code, r.Body)
	}
	if !strings.HasPrefix(rec.calls[1], "start_job::") {
		t.Fatalf("under allow all the start carried an approval: %v", rec.calls[1])
	}
}

func TestACommandTooLongToShowTheOwnerIsNeverAsked(t *testing.T) {
	c := newComputerTools(t)
	rec := c.withJobs(t)
	admit := c.admit(c.token, c.n.id)
	w := c.post(admit, toolCall("start_job", map[string]any{"command": strings.Repeat("echo hello; ", 80)}))
	if ran(w) || rec.count() != 0 || c.rows(c.execution) != 0 {
		t.Fatalf("a command the owner can't be shown in full: %d %s", w.Code, w.Body)
	}
}
