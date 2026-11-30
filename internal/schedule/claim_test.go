package schedule

import (
	"context"
	"errors"
	"testing"
	"time"
)

func (w *world) claimedDuring(kind Kind, during func(Job)) error {
	w.t.Helper()
	var got error
	called := false
	handler := func(ctx context.Context, j Job) error {
		called = true
		during(j)
		tx, err := w.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		got = w.s.Claim(ctx, tx, j)
		return nil
	}
	if err := w.s.Register(kind, handler); err != nil {
		w.t.Fatal(err)
	}
	w.w(Job{Kind: kind, UserID: w.alice, WorkspaceID: w.ws, DedupeKey: "k", RunAt: w.clock.now()})
	w.run()
	if !called {
		w.t.Fatal("the handler never ran")
	}
	return got
}

func (w *world) w(j Job) {
	w.t.Helper()
	if !w.schedule(j) {
		w.t.Fatal("the job was not made")
	}
}

func TestClaimIsGivenToTheRunningJobOfAnOwnerWithAccess(t *testing.T) {
	w := newWorld(t)
	if err := w.claimedDuring("test.claim", func(Job) {}); err != nil {
		t.Fatalf("Claim of a job that holds its lease = %v, want nil", err)
	}
}

func TestClaimIsLostWhenTheJobWasMadeAgainWhileItRan(t *testing.T) {
	w := newWorld(t)
	err := w.claimedDuring("test.claim", func(j Job) {
		j.RunAt = j.RunAt.Add(time.Hour)
		if _, err := w.s.Reschedule(context.Background(), w.db, j); err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("Claim after the job was rescheduled = %v, want ErrClaimLost", err)
	}
}

func TestClaimRefusesAnOwnerWhoWasDisabledWhileTheJobRan(t *testing.T) {
	w := newWorld(t)
	err := w.claimedDuring("test.claim", func(Job) {
		exec(t, w.db, `UPDATE users SET disabled_at = ? WHERE id = ?`, stamp(w.clock.now()), w.alice)
	})
	if !errors.Is(err, ErrOwnerDisabled) {
		t.Fatalf("Claim of a disabled owner's job = %v, want ErrOwnerDisabled", err)
	}
}

func TestClaimOfAServerKindDoesNotAskTheOwnersAccess(t *testing.T) {
	w := newWorld(t)
	var got error
	handler := func(ctx context.Context, j Job) error {
		exec(t, w.db, `UPDATE users SET disabled_at = ? WHERE id = ?`, stamp(w.clock.now()), w.alice)
		tx, err := w.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		got = w.s.Claim(ctx, tx, j)
		return nil
	}
	if err := w.s.RegisterServer("test.server.claim", handler); err != nil {
		t.Fatal(err)
	}
	w.w(Job{Kind: "test.server.claim", UserID: w.alice, WorkspaceID: w.ws, DedupeKey: "k", RunAt: w.clock.now()})
	w.run()
	if got != nil {
		t.Fatalf("Claim of a server kind's job whose owner is disabled = %v, want nil", got)
	}
}
