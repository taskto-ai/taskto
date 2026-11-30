package routines

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestRoutineListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	list, err := w.svc.List(ctx, w.ws, w.bob)
	if err != nil || len(list) != 0 {
		t.Fatalf("routines: %v, %v", list, err)
	}
	nonnull.Require(t, RoutineList{Routines: list})
	r := w.create(w.bob, "Empty")
	runs, err := w.svc.Runs(ctx, w.ws, w.bob, r.ID)
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs: %v, %v", runs, err)
	}
	nonnull.Require(t, RunList{Runs: runs})
}
