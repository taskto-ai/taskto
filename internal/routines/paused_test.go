package routines

import (
	"context"
	"testing"
	"time"
)

func TestARoutineMadeByCreatePausedIsNeverRunning(t *testing.T) {
	w := newWorld(t)
	r, err := w.svc.CreatePaused(context.Background(), w.ws, w.ann, input("Proposed"))
	if err != nil {
		t.Fatal(err)
	}
	if r.PausedAt == nil || r.NextRunAt != nil {
		t.Fatalf("created paused = %+v, want paused with no next run", r)
	}
	var stored *string
	if err := w.db.QueryRow(`SELECT paused_at FROM routines WHERE id = ?`, r.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == nil {
		t.Fatal("the row was stored running: it must be inserted paused")
	}
}

func TestCreateStillMakesARunningRoutine(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Running")
	if r.PausedAt != nil || r.NextRunAt == nil {
		t.Fatalf("created = %+v, want running", r)
	}
}

func TestCreatePausedKeepsTheMembershipAndTheLimit(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.CreatePaused(context.Background(), w.other, w.ann, input("Not a member")); code(err) != "routine_not_found" {
		t.Fatalf("a non-member: %v", err)
	}
	for i := 0; i < MaxPerPerson; i++ {
		if _, err := w.svc.CreatePaused(context.Background(), w.ws, w.ann, input("Proposed")); err != nil {
			t.Fatalf("routine %d: %v", i, err)
		}
	}
	if _, err := w.svc.CreatePaused(context.Background(), w.ws, w.ann, input("One too many")); code(err) != "routine_limit" {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestAChangeAgainstAVersionThePersonDidNotSeeChangesNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r, err := w.svc.CreatePaused(ctx, w.ws, w.ann, input("Proposed"))
	if err != nil {
		t.Fatal(err)
	}
	seen := r.Version
	title := "Rewritten by the agent"
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}

	no := false
	_, err = w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no, IfVersion: &seen})
	if code(err) != "routine_changed" {
		t.Fatalf("turning on a stale version: %v, want routine_changed", err)
	}
	got, err := w.svc.Get(ctx, w.ws, w.ann, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PausedAt == nil || got.Title != title {
		t.Fatalf("after the refusal = %+v, want it still paused", got)
	}

	current := got.Version
	on, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no, IfVersion: &current})
	if err != nil {
		t.Fatal(err)
	}
	if on.PausedAt != nil {
		t.Fatalf("turning on the current version = %+v, want running", on)
	}
}

func TestTwoChangesInOneInstantOrAfterTheClockWentBackNeverShareAVersion(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r, err := w.svc.CreatePaused(ctx, w.ws, w.ann, input("Proposed"))
	if err != nil {
		t.Fatal(err)
	}
	seen := []int64{r.Version}
	for i, title := range []string{"One", "Two", "Three"} {
		if i == 2 {
			w.now = w.now.Add(-time.Hour)
		}
		title := title
		changed, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title})
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, changed.Version)
	}
	for i := range seen {
		for j := i + 1; j < len(seen); j++ {
			if seen[i] == seen[j] {
				t.Fatalf("versions %v: change %d and %d share one", seen, i, j)
			}
		}
	}
	no := false
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no, IfVersion: &seen[1]}); code(err) != "routine_changed" {
		t.Fatalf("turning on a version read before two later changes: %v", err)
	}
}

func TestTurningOnTheVersionShownThenAnEditLeavesTheEditPaused(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r, err := w.svc.CreatePaused(ctx, w.ws, w.ann, input("Proposed"))
	if err != nil {
		t.Fatal(err)
	}
	no, yes := false, true
	seen := r.Version
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no, IfVersion: &seen}); err != nil {
		t.Fatal(err)
	}
	prompt := "Something else entirely."
	edited, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Prompt: &prompt, Paused: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if edited.PausedAt == nil || edited.Version == seen {
		t.Fatalf("an edit after the turn on = %+v", edited)
	}
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no, IfVersion: &seen}); code(err) != "routine_changed" {
		t.Fatalf("the old card again: %v", err)
	}
}

func TestPausingAPausedRoutineAgainChangesNothingNotEvenItsVersion(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r, err := w.svc.CreatePaused(ctx, w.ws, w.ann, input("Proposed"))
	if err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(time.Minute)
	yes := true
	again, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if again.Version != r.Version || again.UpdatedAt != r.UpdatedAt || again.PausedAt == nil {
		t.Fatalf("pausing a paused routine: version %d at %s, was %d at %s", again.Version, again.UpdatedAt, r.Version, r.UpdatedAt)
	}
}

func TestAVersionAloneIsNotAChange(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Only a version")
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{IfVersion: &r.Version}); err == nil {
		t.Fatal("a patch with only if_version was accepted")
	}
}

func TestAVersionOfSomeoneElsesRoutineIsStillNotFound(t *testing.T) {
	w := newWorld(t)
	r := w.create(w.ann, "Ann's")
	stale := int64(0)
	no := false
	if _, err := w.svc.Update(context.Background(), w.ws, w.bob, r.ID, Patch{Paused: &no, IfVersion: &stale}); code(err) != "routine_not_found" {
		t.Fatalf("another member's stale version: %v, want routine_not_found and not routine_changed", err)
	}
}
