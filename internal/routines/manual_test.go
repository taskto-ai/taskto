package routines

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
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
	if _, err := w.svc.RunNow(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatalf("after a minute: %v", err)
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
