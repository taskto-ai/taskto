package routines

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

func routineSidecar(t *testing.T) *agentrt.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "routine-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "a.sock")
	config := filepath.Join(dir, "p.json")
	if err := os.WriteFile(config, []byte(`{"providers":[{"id":"script","kind":"script"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "../../agent/dist/test-entry.js")
	cmd.Env = append(os.Environ(), "TASKTO_AGENT_PROVIDERS="+config, "TASKTO_AGENT_DB="+filepath.Join(dir, "agent.db"), "TASKTO_AGENT_SOCKET="+socket)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	client := agentrt.New(socket)
	deadline := time.Now().Add(20 * time.Second)
	for client.Healthy(t.Context()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("sidecar not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return client
}

func TestRealAgentLimitedRoutine(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	for _, tc := range []string{"resume", "revoked", "paused", "cancel", "off", "deleted"} {
		t.Run(tc, func(t *testing.T) {
			w := &runWorld{world: newWorld(t)}
			var clock atomic.Int64
			w.sch = schedule.New(w.db, access.New(w.db, nil), schedule.Options{Clock: func() time.Time { return time.UnixMilli(clock.Load()) }})
			if err := w.svc.Enable(w.sch); err != nil {
				t.Fatal(err)
			}
			clock.Store(w.now.UnixMilli())
			due := func(at time.Time) {
				w.now = at
				clock.Store(at.UnixMilli())
				w.runDue()
			}
			client := routineSidecar(t)
			ctx := t.Context()
			svc := conversations.New(w.db, func(context.Context) (conversations.Runtime, error) { return conversations.Client(client), nil })
			svc.SetPolicy(agentpolicy.New(w.db))
			t.Cleanup(func() { _ = svc.Close(context.Background()) })
			var revoked atomic.Bool
			script := choice("script", providers.ScopeWorkspace, "script-1")
			w.offer(script)
			svc.SetContinueModels(func(context.Context, conversations.Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
				if revoked.Load() {
					return []providers.Choice{w.workspaceChoice("other")}, nil
				}
				return []providers.Choice{script}, nil
			})
			if err := svc.EnableSettling(w.sch); err != nil {
				t.Fatal(err)
			}
			w.svc.SetConversations(svc)
			if tc != "off" {
				w.exec(`INSERT INTO cli_switching (user_id,wait_for_limit) VALUES (?,1)`, w.ann)
			}
			in := input("Limited")
			in.Prompt = "fail:script"
			r, err := w.svc.Create(ctx, w.ws, w.ann, in)
			if err != nil {
				t.Fatal(err)
			}
			w.at(firstDue)
			clock.Store(w.now.UnixMilli())
			run := w.startedRun(r)
			due(w.now.Add(time.Minute))
			if tc == "off" {
				if w.countJobs(conversations.KindLimitWait) != 0 || w.runs(r.ID)[0].state != RunFailed {
					t.Fatal("off by default did not fail immediately")
				}
				return
			}
			j, err := w.job(conversations.KindLimitWait, w.ann, itoa(*run.conversation))
			if err != nil || j.RunAt.Sub(w.now) != time.Hour {
				t.Fatalf("no one-hour wait: %v %+v run=%+v", err, j, w.runs(r.ID))
			}
			switch tc {
			case "revoked":
				revoked.Store(true)
			case "paused":
				pause := true
				if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &pause}); err != nil {
					t.Fatal(err)
				}
			case "deleted":
				w.exec(`DELETE FROM routines WHERE id=?`, r.ID)
				if w.countJobs(conversations.KindLimitWait) != 0 {
					t.Fatal("wait after deletion")
				}
				return
			case "cancel":
				if _, err := w.sch.Cancel(ctx, w.db, w.ann, j.Kind, j.DedupeKey); err != nil {
					t.Fatal(err)
				}
			}
			due(j.RunAt.Add(time.Second))
			if tc != "resume" {
				due(w.now.Add(time.Minute))
				if w.scalar(`SELECT COUNT(*) FROM continue_attempts`) != 0 || w.runs(r.ID)[0].state != RunFailed {
					t.Fatalf("refused wait: %+v", w.runs(r.ID))
				}
				return
			}
			if got := w.scalar(`SELECT count(*) FROM continue_attempts WHERE state IN ('admitted','settled')`); got != 1 {
				t.Fatalf("%d admitted resumes", got)
			}
			if w.scalar(`SELECT COUNT(*) FROM routine_runs rr JOIN conversations c ON c.id=rr.conversation_id WHERE rr.id=? AND rr.waiting='' AND rr.wait_count=1 AND rr.submission_id<>c.origin_submission`, run.id) != 1 {
				t.Fatal("the resumed submission did not replace the failed submission in the same run")
			}
			due(w.now.Add(time.Minute))
			if w.runCount(r.ID) != 1 || w.runs(r.ID)[0].state != RunRunning || w.countJobs(conversations.KindLimitWait) != 1 {
				t.Fatalf("second limited attempt: %+v", w.runs(r.ID))
			}
		})
	}
}
