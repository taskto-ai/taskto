package serversettings

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) workspace(name string) int64 {
	w.t.Helper()
	return w.exec(`INSERT INTO workspaces (name) VALUES (?)`, name)
}

func (w *world) eventsIn(workspace int64, at time.Time, n int) {
	w.t.Helper()
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, 'logout')`, retention.Stamp(at), workspace)
	}
}

func (w *world) auditWindowOf(workspace int64, days int) {
	w.t.Helper()
	w.exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, ?, 1, ?)`,
		workspace, days, retention.Stamp(savedAt.Add(-day)))
}

func (w *world) auditWindowDays(workspace int64) (days *int64, version int64) {
	w.t.Helper()
	if err := w.db.QueryRow(`SELECT keep_days, version FROM workspace_audit_retention WHERE workspace_id = ?`, workspace).Scan(&days, &version); err != nil {
		w.t.Fatal(err)
	}
	return days, version
}

func (w *world) workspaceAudit() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'audit_retention_changed'`)
}

func TestTheReceiptOfAShorterServerAuditRetentionCountsEachWorkspacesEffectiveWindow(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	short, plain := w.workspace("Short"), w.workspace("Plain")
	w.auditWindowOf(short, 30)
	w.eventsIn(short, savedAt.Add(-40*day), 2)
	w.eventsIn(plain, savedAt.Add(-40*day), 1)
	w.eventsIn(plain, savedAt.Add(-100*day), 1)
	w.auditEventsAt(savedAt.Add(-100*day), 1)
	lower := []Change{Set("audit_retention", "90")}

	good := receiptOf(t, w.preview(s, lower...), "audit_retention")
	if good.Count != 4 {
		t.Fatalf("the preview counted %d, want the 2 the short workspace's own window removes and the 2 the server's 90 days removes", good.Count)
	}
	smaller := good
	smaller.Count = 2
	was := w.snapshot()
	_, err := s.ApplyReceipts(context.Background(), w.op, lower, []Receipt{smaller})
	wantReceiptRefusal(t, err, "audit_retention", 4)
	w.wantUnchanged(was)
	if _, err := s.ApplyReceipts(context.Background(), w.op, lower, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
}

func TestAnAuditWindowThatTheShorterServerValueLeavesUnusedIsClearedAndAuditedAndANoLongerOneKept(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	longer, equal, shorter := w.workspace("Longer"), w.workspace("Equal"), w.workspace("Shorter")
	w.auditWindowOf(longer, 120)
	w.auditWindowOf(equal, 90)
	w.auditWindowOf(shorter, 60)
	w.lowered(s, Set("audit_retention", "90"))

	for _, workspace := range []int64{longer, equal} {
		if days, version := w.auditWindowDays(workspace); days != nil || version != 2 {
			t.Fatalf("a window the server no longer exceeds is %v at version %d", days, version)
		}
	}
	if days, version := w.auditWindowDays(shorter); days == nil || *days != 60 || version != 1 {
		t.Fatalf("a window still shorter than the server is %v at version %d", days, version)
	}
	if w.workspaceAudit() != 2 {
		t.Fatalf("%d audit events, want one per cleared window", w.workspaceAudit())
	}
	var workspace, actor int64
	var details string
	if err := w.db.QueryRow(`SELECT workspace_id, actor_id, details FROM audit_events WHERE action = 'audit_retention_changed' AND target_id = ?`, longer).Scan(&workspace, &actor, &details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	var by sql.NullInt64
	if err := w.db.QueryRow(`SELECT updated_by FROM workspace_audit_retention WHERE workspace_id = ?`, longer).Scan(&by); err != nil || by.Valid {
		t.Fatalf("a window the server cleared names %v as its person, %v", by, err)
	}
	if workspace != longer || actor != w.op || d["cleared"] != true || d["server_shortened"] != true || len(d) != 2 {
		t.Fatalf("the event: workspace %d, actor %d, %v", workspace, actor, d)
	}
}

func TestARaisedServerAuditRetentionDoesNotReviveAWindowTheLoweringCleared(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	cleared, kept := w.workspace("Cleared"), w.workspace("Kept")
	w.auditWindowOf(cleared, 120)
	w.auditWindowOf(kept, 60)
	w.lowered(s, Set("audit_retention", "90"))
	if err := s.Update(context.Background(), w.op, []Change{Set("audit_retention", "200")}); err != nil {
		t.Fatal(err)
	}
	windows, err := retention.WorkspaceWindows(context.Background(), w.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 || windows[0].Workspace != kept {
		t.Fatalf("after the server was lowered and raised, the windows in force are %+v: the cleared one came back without a receipt", windows)
	}
}

func TestARefusedLoweringAndAnyRaiseLeaveEveryWorkspacesAuditWindowAlone(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	workspace := w.workspace("Long")
	w.auditWindowOf(workspace, 120)
	w.eventsIn(workspace, savedAt.Add(-130*day), 1)
	was := w.snapshot()
	wantReceiptRefusal(t, s.Update(context.Background(), w.op, []Change{Set("audit_retention", "90")}), "audit_retention", 1)
	w.wantUnchanged(was)
	if days, version := w.auditWindowDays(workspace); days == nil || *days != 120 || version != 1 || w.workspaceAudit() != 0 {
		t.Fatalf("a refused lowering left the window at %v, version %d, %d events", days, version, w.workspaceAudit())
	}
	for _, value := range []string{"500", "off"} {
		if err := s.Update(context.Background(), w.op, []Change{Set("audit_retention", value)}); err != nil {
			t.Fatal(err)
		}
		if days, version := w.auditWindowDays(workspace); days == nil || *days != 120 || version != 1 || w.workspaceAudit() != 0 {
			t.Fatalf("raising to %s left the window at %v, version %d, %d events", value, days, version, w.workspaceAudit())
		}
	}
}

func TestAnotherSettingsLoweringNeverTouchesAWorkspacesAuditWindow(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	workspace := w.workspace("Long")
	w.auditWindowOf(workspace, 60)
	w.lowered(s, Set("app_deleted_retention", "30"))
	if days, version := w.auditWindowDays(workspace); days == nil || *days != 60 || version != 1 {
		t.Fatalf("lowering the deleted-record retention changed a workspace's audit window: %v, version %d", days, version)
	}
}

func TestTheSweepAfterAServerLoweringKeepsAShorterWorkspaceWindowAndCutsTheOthersAtTheConfirmedMoment(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	short, plain := w.workspace("Short"), w.workspace("Plain")
	w.auditWindowOf(short, 30)
	w.eventsIn(short, savedAt.Add(-40*day), 1)
	w.eventsIn(plain, savedAt.Add(-100*day), 2)
	w.lowered(s, Set("audit_retention", "90"))
	later := savedAt.Add(3 * day)
	w.eventsIn(plain, later.Add(-90*day-time.Hour), 4)

	n, err := audit.Sweep(context.Background(), w.db, s.Policy("audit_retention"), later)
	if err != nil || n != 3 {
		t.Fatalf("the first sweep removed %d, %v: want the short workspace's 40 day old event and the 2 the confirmed 90 days counted, not the 4 that aged in after", n, err)
	}
	n, err = audit.Sweep(context.Background(), w.db, s.Policy("audit_retention"), later)
	if err != nil || n != 4 {
		t.Fatalf("the next sweep removed %d, %v", n, err)
	}
}
