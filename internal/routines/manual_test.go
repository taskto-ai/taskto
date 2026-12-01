package routines

import (
	"context"
	"errors"
	"testing"
	"time"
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
