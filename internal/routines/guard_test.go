package routines

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestAGuardThatRefusesInsideTheTransactionStopsEveryWrite(t *testing.T) {
	w := newWorld(t)
	existing := w.create(w.ann, "Existing")
	refused := errors.New("grant revoked")
	var inTx bool
	svc := w.svc.WithWriteGuard(func(_ context.Context, tx *sql.Tx) error {
		inTx = tx != nil
		return refused
	})
	ctx := context.Background()
	if _, err := svc.Create(ctx, w.ws, w.ann, input("Guarded")); !errors.Is(err, refused) || !inTx {
		t.Fatalf("create = %v in a transaction %v, want the guard's refusal", err, inTx)
	}
	if _, err := svc.CreatePaused(ctx, w.ws, w.ann, input("Guarded paused")); !errors.Is(err, refused) {
		t.Fatalf("create paused = %v, want the guard's refusal", err)
	}
	title := "Changed"
	if _, err := svc.Update(ctx, w.ws, w.ann, existing.ID, Patch{Title: &title}); !errors.Is(err, refused) {
		t.Fatalf("update = %v, want the guard's refusal", err)
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 1 {
		t.Fatalf("%d routines, want only the existing one", n)
	}
	if got := w.scalar(`SELECT count(*) FROM routines WHERE title = 'Changed'`); got != 0 {
		t.Fatal("a refused update changed the routine")
	}
}

func TestAGuardThatAllowsLeavesWritesAsTheyWere(t *testing.T) {
	w := newWorld(t)
	svc := w.svc.WithWriteGuard(func(context.Context, *sql.Tx) error { return nil })
	ctx := context.Background()
	r, err := svc.Create(ctx, w.ws, w.ann, input("Allowed"))
	if err != nil {
		t.Fatal(err)
	}
	title := "Renamed"
	if _, err := svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
}
