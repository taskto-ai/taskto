package recordstore

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestAnUpdateChecksRefsAndKeepsInstants(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared := w.at(w.shared, 0)
	w.collection(w.alice, shared, "people", bills(access.ScopeOwn))
	w.collection(w.alice, shared, "tasks", decl(access.ScopeAll, map[string]Field{
		"owner": {Type: Ref},
		"due":   {Type: DateTime},
	}))
	theirs := w.add(w.carol, shared, "people", map[string]any{"number": "C"})
	ours := w.add(w.alice, shared, "people", map[string]any{"number": "A"})
	task := w.add(w.alice, shared, "tasks", map[string]any{"owner": ours.ID})
	records := w.svc.Records()
	_, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "tasks", task.ID, 1, map[string]any{"owner": theirs.ID})
	wantReason(t, err, "owner", BadRef)
	r, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "tasks", task.ID, 1, map[string]any{"due": "2026-06-01T12:00:00+02:00"})
	if err != nil || r.Data["due"] != "2026-06-01T10:00:00.000000000Z" {
		t.Fatalf("an update's datetime: %+v, %v", r.Data, err)
	}
	if _, err := records.Update(ctx, Actor{ID: w.carol, Via: ViaAPI}, shared, "tasks", task.ID, 2, map[string]any{"due": nil}); err != nil {
		t.Fatalf("an update that leaves a ref the caller can't read untouched: %v", err)
	}
}
