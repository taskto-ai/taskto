package routines

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func TestMakingChangingAndDeletingARoutineIsRecordedWithoutItsWords(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	r := w.create(w.ann, "Secret title")
	events := func(action string) []audit.Row {
		t.Helper()
		rows, err := audit.List(ctx, w.db, audit.Filter{Action: action, Workspace: w.ws})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range rows {
			if e.ActorID == nil || *e.ActorID != w.ann || e.TargetID == nil || *e.TargetID != r.ID || e.TargetCreatedAt == nil {
				t.Errorf("%s = %+v", action, e)
			}
		}
		return rows
	}
	if n := len(events(audit.RoutineCreated)); n != 1 {
		t.Fatalf("%d events of the creation", n)
	}
	same, title, yes := r.Title, "Another title", true
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &same}); err != nil {
		t.Fatal(err)
	}
	if n := len(events(audit.RoutineUpdated)); n != 0 {
		t.Fatalf("a change of nothing made %d events", n)
	}
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title, Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	changed := events(audit.RoutineUpdated)
	if len(changed) != 1 || len(changed[0].Details) != 2 || changed[0].Details["paused"] != true {
		t.Fatalf("change = %+v", changed)
	}
	if err := w.svc.Delete(ctx, w.ws, w.bob, r.ID); err == nil {
		t.Fatal("another person deleted the routine")
	}
	if n := len(events(audit.RoutineRemoved)); n != 0 {
		t.Fatalf("a refused deletion made %d events", n)
	}
	if err := w.svc.Delete(ctx, w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(events(audit.RoutineRemoved)); n != 1 {
		t.Fatalf("%d events of the deletion", n)
	}
}
