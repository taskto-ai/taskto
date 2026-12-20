package serversettings

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"taskto.ai/taskto/internal/retention"
)

func (w *world) space(name string) int64 {
	w.t.Helper()
	return w.exec(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?)`, w.setup, name)
}

func (w *world) deletedIn(space int64, at time.Time, n int) {
	w.t.Helper()
	var collection int64
	if err := w.db.QueryRow(`SELECT id FROM record_collections WHERE space_id = ? AND name = 'bills'`, space).Scan(&collection); err != nil {
		collection = w.exec(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
			SELECT id, generation, 'bills', 1, '{}' FROM spaces WHERE id = ?`, space)
	}
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(at))
	}
}

func (w *world) windowOf(space int64, days int) {
	w.t.Helper()
	w.exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		SELECT id, workspace_id, generation, ?, 1, ? FROM spaces WHERE id = ?`, days, retention.Stamp(savedAt.Add(-day)), space)
}

func (w *world) windowDays(space int64) (days *int64, version int64) {
	w.t.Helper()
	if err := w.db.QueryRow(`SELECT keep_days, version FROM space_retention WHERE space_id = ?`, space).Scan(&days, &version); err != nil {
		w.t.Fatal(err)
	}
	return days, version
}

func (w *world) spaceAudit() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'space_retention_changed'`)
}

func TestTheReceiptOfAShorterServerValueCountsEachSpacesEffectiveWindow(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	short, plain := w.space("Short"), w.space("Plain")
	w.windowOf(short, 10)
	w.deletedIn(short, savedAt.Add(-20*day), 2)
	w.deletedIn(plain, savedAt.Add(-20*day), 1)
	w.deletedIn(plain, savedAt.Add(-40*day), 1)
	lower := []Change{Set("app_deleted_retention", "30")}

	good := receiptOf(t, w.preview(s, lower...), "app_deleted_retention")
	if good.Count != 3 {
		t.Fatalf("the preview counted %d, want the 2 the space's own window removes and the 1 the server's 30 days removes", good.Count)
	}
	smaller := good
	smaller.Count = 1
	was := w.snapshot()
	_, err := s.ApplyReceipts(context.Background(), w.op, lower, []Receipt{smaller})
	wantReceiptRefusal(t, err, "app_deleted_retention", 3)
	w.wantUnchanged(was)
	if _, err := s.ApplyReceipts(context.Background(), w.op, lower, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
}

func TestAWindowThatTheShorterServerValueLeavesUnusedIsClearedAndAuditedAndANoLongerOneKept(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	longer, equal, shorter := w.space("Longer"), w.space("Equal"), w.space("Shorter")
	w.windowOf(longer, 60)
	w.windowOf(equal, 30)
	w.windowOf(shorter, 20)
	w.lowered(s, Set("app_deleted_retention", "30"))

	for _, space := range []int64{longer, equal} {
		if days, version := w.windowDays(space); days != nil || version != 2 {
			t.Fatalf("a window the server no longer exceeds is %v at version %d", days, version)
		}
	}
	if days, version := w.windowDays(shorter); days == nil || *days != 20 || version != 1 {
		t.Fatalf("a window still shorter than the server is %v at version %d", days, version)
	}
	if w.spaceAudit() != 2 {
		t.Fatalf("%d audit events, want one per cleared window", w.spaceAudit())
	}
	var workspace, actor int64
	var details string
	if err := w.db.QueryRow(`SELECT workspace_id, actor_id, details FROM audit_events WHERE action = 'space_retention_changed' AND target_id = ?`, longer).Scan(&workspace, &actor, &details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	var by sql.NullInt64
	if err := w.db.QueryRow(`SELECT updated_by FROM space_retention WHERE space_id = ?`, longer).Scan(&by); err != nil || by.Valid {
		t.Fatalf("a window the server cleared names %v as its person, %v", by, err)
	}
	if workspace != w.setup || actor != w.op || d["cleared"] != true || d["server_shortened"] != true || len(d) != 2 {
		t.Fatalf("the event: workspace %d, actor %d, %v", workspace, actor, d)
	}
}

func TestARaisedServerValueDoesNotReviveAWindowTheLoweringCleared(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	cleared, kept := w.space("Cleared"), w.space("Kept")
	w.windowOf(cleared, 60)
	w.windowOf(kept, 20)
	w.lowered(s, Set("app_deleted_retention", "30"))
	if err := s.Update(context.Background(), w.op, []Change{Set("app_deleted_retention", "90")}); err != nil {
		t.Fatal(err)
	}
	windows, err := retention.SpaceWindows(context.Background(), w.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 || windows[0].Space != kept {
		t.Fatalf("after the server was lowered and raised, the windows in force are %+v: the cleared one came back without a receipt", windows)
	}
	cut := retention.Resolve(retention.Decision{Keep: 90 * day}, windows, savedAt).Args()
	if cut[0] == "[]" || cut[1] != retention.Stamp(savedAt.Add(-90*day)) {
		t.Fatalf("cutoffs %v", cut)
	}
}

func TestARefusedLoweringAndAnyRaiseLeaveEverySpacesWindowAlone(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	space := w.space("Long")
	w.windowOf(space, 60)
	w.deletedIn(space, savedAt.Add(-70*day), 1)
	was := w.snapshot()
	wantReceiptRefusal(t, s.Update(context.Background(), w.op, []Change{Set("app_deleted_retention", "30")}), "app_deleted_retention", 1)
	w.wantUnchanged(was)
	if days, version := w.windowDays(space); days == nil || *days != 60 || version != 1 || w.spaceAudit() != 0 {
		t.Fatalf("a refused lowering left the window at %v, version %d, %d events", days, version, w.spaceAudit())
	}
	for _, value := range []string{"120", "off"} {
		if err := s.Update(context.Background(), w.op, []Change{Set("app_deleted_retention", value)}); err != nil {
			t.Fatal(err)
		}
		if days, version := w.windowDays(space); days == nil || *days != 60 || version != 1 || w.spaceAudit() != 0 {
			t.Fatalf("raising to %s left the window at %v, version %d, %d events", value, days, version, w.spaceAudit())
		}
	}
}

func TestAnotherSettingsLoweringNeverTouchesASpacesWindow(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	space := w.space("Long")
	w.windowOf(space, 60)
	w.lowered(s, Set("audit_retention", "30"))
	if days, version := w.windowDays(space); days == nil || *days != 60 || version != 1 {
		t.Fatalf("lowering the audit retention changed a space's window: %v, version %d", days, version)
	}
}
