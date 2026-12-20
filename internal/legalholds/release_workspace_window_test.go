package legalholds

import (
	"testing"

	"taskto.ai/taskto/internal/retention"
)

func (w *world) auditWindow(workspace int64, days int) {
	w.t.Helper()
	w.exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, ?, 1, ?)`,
		workspace, days, retention.Stamp(releasedAt.Add(-40*day)))
	w.exec(`INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 1)`, workspace)
}

func TestAWorkspacesOwnShorterAuditWindowSetsWhatAnAuditReleaseCountsAndBounds(t *testing.T) {
	w := newWorld(t)
	w.audit = 90 * day
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-63*day), 3)
	w.event(w.ws, releasedAt.Add(-58*day), 2)
	if p := w.previewOf(w.ann, h.ID); p.Receipt.Counts.Any() {
		t.Fatalf("preview with the server's retention = %+v", p)
	}
	w.auditWindow(w.ws, 60)
	w.auditWindow(w.other, 30)
	p := w.previewOf(w.ann, h.ID)
	if p.Receipt.Counts != (Counts{AuditEvents: 3}) {
		t.Fatalf("preview with the workspace's window = %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err == nil {
		t.Fatal("a release that lets events go needed no receipt")
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	var bound string
	if err := w.db.QueryRow(`SELECT deleted_before FROM legal_hold_releases WHERE hold_id = ?`, h.ID).Scan(&bound); err != nil || bound != retention.Stamp(releasedAt.Add(-60*day)) {
		t.Fatalf("bound = %s, %v", bound, err)
	}
	w.event(w.ws, sweptAt.Add(-61*day), 4)
	if n := w.sweep(sweptAt); n != 3 {
		t.Fatalf("the first sweep removed %d, want the 3 counted and not the 4 that aged in after", n)
	}
	if w.pending() != 0 {
		t.Fatal("a sweep that ran to its end left the release pending")
	}
	if n := w.sweep(sweptAt); n != 6 {
		t.Fatalf("the next sweep removed %d, want the 4 that aged in and the 2 the window now reaches", n)
	}
}
