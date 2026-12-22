package legalholds

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) ageEventsOf(h Hold, at string) {
	w.t.Helper()
	w.exec(`UPDATE audit_events SET at = ? WHERE target_type = 'legal_hold' AND target_id = ? AND workspace_id = ?`, at, h.ID, w.workspaceOf(h))
}

func (w *world) workspaceOf(h Hold) int64 {
	return w.scalar(`SELECT workspace_id FROM legal_holds WHERE id = ?`, h.ID)
}

func (w *world) eventsOf(h Hold) int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE target_type = 'legal_hold' AND target_id = ? AND workspace_id = ?`, h.ID, w.workspaceOf(h))
}

func TestAHoldsOwnEventsOutliveTheAuditRetentionUntilItIsReleased(t *testing.T) {
	w := newWorld(t)
	old := retention.Stamp(releasedAt.Add(-400 * day))
	foreignGen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.foreign)
	held := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	elsewhere := w.place(w.other, w.ann, Input{Kind: KindSpace, SpaceID: &w.foreign, SpaceGeneration: &foreignGen})
	done := w.place(w.ws, w.ann, w.auditHold())
	if _, err := w.releaseWith(w.ws, w.ann, done.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, h := range []Hold{held, elsewhere, done} {
		w.ageEventsOf(h, old)
	}
	w.exec(`INSERT INTO audit_events (at, workspace_id, action, target_type, target_id) VALUES (?, ?, 'legal_hold_placed', 'legal_hold', ?)`, old, w.other, held.ID)
	w.event(w.ws, releasedAt.Add(-400*day), 1)

	if n, err := audit.CountBefore(context.Background(), w.db, releasedAt.Add(-30*day)); err != nil || n != 4 {
		t.Fatalf("the operator's count = %d, %v: want the released hold's two, the logout and the event of another workspace", n, err)
	}
	if n, err := audit.CountWorkspaceBefore(context.Background(), w.db, w.ws, releasedAt.Add(-30*day)); err != nil || n != 1 {
		t.Fatalf("the workspace's count = %d, %v", n, err)
	}
	windows, err := retention.WorkspaceWindows(context.Background(), w.db)
	if err != nil {
		t.Fatal(err)
	}
	shorter := retention.ResolveWorkspaces(retention.Decision{Keep: 30 * day}, windows, releasedAt)
	if n, err := audit.CountExpired(context.Background(), w.db, shorter); err != nil || n != 4 {
		t.Fatalf("the receipt's count of a shorter retention = %d, %v", n, err)
	}
	if n := w.sweep(releasedAt); n != 4 {
		t.Fatalf("the sweep removed %d", n)
	}
	if w.eventsOf(held) != 1 || w.eventsOf(elsewhere) != 1 {
		t.Fatal("the sweep removed an event of a hold in force")
	}
	if w.eventsOf(done) != 0 || w.logouts() != 0 {
		t.Fatal("a released hold's events or another event outlived the retention")
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND target_type = 'legal_hold'`, w.other) != 1 {
		t.Fatal("an event of another workspace naming the hold's id was kept")
	}

	_, err = w.releaseWith(w.ws, w.ann, held.ID, nil)
	wantCode(t, err, "legal_hold_release_confirmation_required")
	p := w.previewOf(w.ann, held.ID)
	if p.Receipt.Counts != (Counts{AuditEvents: 1}) {
		t.Fatalf("preview = %+v", p.Receipt.Counts)
	}
	if _, err := w.releaseWith(w.ws, w.ann, held.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	if n := w.sweep(releasedAt); n != 1 {
		t.Fatalf("the sweep after the release removed %d", n)
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE target_id = ? AND action = 'legal_hold_released'`, held.ID) != 1 || w.eventsOf(held) != 1 {
		t.Fatal("after the release, the placement should go by the retention and the new release event stay")
	}
}

func TestAnAuditRangeReleaseCountsItsOwnEventOnceAndNotAnotherHoldsInForce(t *testing.T) {
	w := newWorld(t)
	inRange := retention.Stamp(releasedAt.Add(-200 * day))
	ranged := w.place(w.ws, w.ann, w.auditHold())
	space := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	w.ageEventsOf(ranged, inRange)
	w.ageEventsOf(space, inRange)
	w.event(w.ws, releasedAt.Add(-200*day), 2)

	p := w.previewOf(w.ann, ranged.ID)
	if p.Receipt.Counts != (Counts{AuditEvents: 3}) {
		t.Fatalf("preview = %+v: want the two logouts and the hold's own placement", p.Receipt.Counts)
	}
	if _, err := w.releaseWith(w.ws, w.ann, ranged.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	if err := retention.EndReleases(context.Background(), w.db, retention.KindAuditHold, releasedAt.Add(day)); err != nil {
		t.Fatal(err)
	}
	if n := w.sweep(releasedAt.Add(day)); n != 3 || w.eventsOf(space) != 1 {
		t.Fatalf("the sweep removed %d; the space hold's events left: %d", n, w.eventsOf(space))
	}
}
