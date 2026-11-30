package schedule

import (
	"context"
	"testing"
	"time"
)

func TestRearmRunningEndsTheClaimOfAPersonsRunningJobAndNoOthers(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	h := w.register(remind)
	later := w.clock.now().Add(time.Hour)

	if live, err := w.s.RearmRunning(ctx, w.db, w.alice, remind, later); err != nil || live {
		t.Fatalf("with no job: live = %v, err = %v, want neither", live, err)
	}
	w.schedule(w.job("a", 0))
	before := w.find(w.alice, "a")
	if live, err := w.s.RearmRunning(ctx, w.db, w.alice, remind, later); err != nil || !live {
		t.Fatalf("with a pending job: live = %v, err = %v, want it live", live, err)
	}
	if after := w.find(w.alice, "a"); after.Revision != before.Revision || !after.RunAt.Equal(before.RunAt) {
		t.Fatalf("a pending job was changed: before %+v, after %+v", before, after)
	}

	var otherLive, otherHeld, live, held bool
	h.answer = func(_ int, j Job) error {
		var err error
		if otherLive, err = w.s.RearmRunning(ctx, w.db, w.bob, remind, later); err != nil {
			return err
		}
		if otherHeld, err = w.s.Holds(ctx, w.db, j); err != nil {
			return err
		}
		if live, err = w.s.RearmRunning(ctx, w.db, j.UserID, remind, later); err != nil {
			return err
		}
		held, err = w.s.Holds(ctx, w.db, j)
		return err
	}
	w.run()
	if otherLive || !otherHeld {
		t.Fatalf("another person's call: live = %v, claim kept = %v, want no job and the claim kept", otherLive, otherHeld)
	}
	if !live || held {
		t.Fatalf("the person's own call: live = %v, claim kept = %v, want a live job whose claim ended", live, held)
	}
	got := w.find(w.alice, "a")
	if got.State != StatePending || !got.RunAt.Equal(later) {
		t.Fatalf("job = %+v, want it pending at %v: the run that was re-armed must not settle it", got, later)
	}
}
