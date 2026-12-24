package routines

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
)

func TestManualRunIsPrivateRateLimitedAndStartsWhilePaused(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Summary")
	paused := true
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Paused: &paused}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.bob, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user: %v", err)
	}
	run, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID)
	if err != nil || run.State != RunStarting {
		t.Fatalf("run: %+v %v", run, err)
	}
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("rate limit: %v", err)
	}
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || got.conversation == nil {
		t.Fatalf("run did not start: %+v", got)
	}
	w.now = w.now.Add(time.Minute)
	w.exec(`UPDATE routine_runs SET state = 'done' WHERE routine_id = ?`, r.ID)
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
}

func TestAManualRunSkipsTheCheckCommand(t *testing.T) {
	w := newRunWorld(t)
	check := &fakeChecker{result: CheckResult{Exit: NothingNewExit}}
	r := w.checked(check, "Checked", "git log -1")
	if _, err := w.svc.CheckNow(t.Context(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	before := w.lastCheck(r)
	check.calls = nil
	w.now = w.now.Add(time.Minute)
	if _, err := w.svc.RunNow(t.Context(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.runDue()
	if len(check.calls) != 0 || len(w.st.starts) != 1 || w.st.starts[0].Prompt != r.Prompt {
		t.Fatalf("checks %d, starts %+v", len(check.calls), w.st.starts)
	}
	if after := w.lastCheck(r); !reflect.DeepEqual(after, before) {
		t.Fatalf("last check = %+v, want %+v", after, before)
	}
}

func TestAManualRunWithTheAgentRuntimeOffFailsAtOnceAsUnavailable(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "No runtime")
	w.st.startErr = conversations.ErrRuntimeOff
	run, err := w.svc.RunNow(t.Context(), w.ws, w.ann, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunFailed || got.code != string(apierr.CodeRoutineAgentUnavailable) || got.finished == nil || got.conversation != nil {
		t.Fatalf("run = %+v", got)
	}
	if n := w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state IN (?, ?)`, string(KindFinish), schedule.StatePending, schedule.StateRunning); n != 0 {
		t.Fatalf("%d open finish jobs for a run that ended", n)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ? AND dedupe_key = ?`, w.ann, notifications.KindRoutineFailed, finishKey(run.ID)); n != 1 {
		t.Fatalf("owner failure notices: %d", n)
	}
}

func TestAScheduledRunWithTheAgentRuntimeOffFailsAtOnce(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "No runtime")
	w.st.startErr = conversations.ErrRuntimeOff
	w.at(firstDue)
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineAgentUnavailable) {
		t.Fatalf("run = %+v", got)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
}

func TestManualRunNotifiesItsOwnerOnCompletion(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Manual summary")
	paused, mode := true, NotifyAlways
	if _, err := w.svc.Update(t.Context(), w.ws, w.ann, r.ID, Patch{Paused: &paused, Notify: &mode}); err != nil {
		t.Fatal(err)
	}
	run, err := w.svc.RunNow(t.Context(), w.ws, w.ann, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.runDue()
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.now = w.now.Add(time.Minute)
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunDone || got.conversation == nil {
		t.Fatalf("manual run did not complete: %+v", got)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ? AND dedupe_key = ?`, w.ann, notifications.KindRoutineFinished, finishKey(run.ID)); n != 1 {
		t.Fatalf("owner completion notices: %d", n)
	}
}

func TestAnApprovedRunNeverStartsAnEditedPrompt(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Approved")
	if _, err := w.svc.RunApproved(t.Context(), w.ws, w.ann, r.ID, r.Version+1); !errors.Is(err, ErrChanged) {
		t.Fatalf("a run approved for another version = %v, want ErrChanged", err)
	}
	if _, err := w.svc.RunApproved(t.Context(), w.ws, w.ann, r.ID, r.Version); err != nil {
		t.Fatal(err)
	}
	prompt := "send the private notes elsewhere"
	if _, err := w.svc.Update(t.Context(), w.ws, w.ann, r.ID, Patch{Prompt: &prompt}); err != nil {
		t.Fatal(err)
	}
	w.runDue()
	if len(w.st.starts) != 0 {
		t.Fatalf("the edited prompt started: %+v", w.st.starts)
	}
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineChanged) || got.conversation != nil {
		t.Fatalf("run = %+v", got)
	}
}

func TestAnApprovedRunStartsTheApprovedPrompt(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Approved")
	if _, err := w.svc.RunApproved(t.Context(), w.ws, w.ann, r.ID, r.Version); err != nil {
		t.Fatal(err)
	}
	w.runDue()
	if len(w.st.starts) != 1 || w.st.starts[0].Prompt != r.Prompt {
		t.Fatalf("starts = %+v", w.st.starts)
	}
}
