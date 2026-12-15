package accountdeletion

import (
	"context"
	"testing"
)

func TestAPurgedAccountIsADeletedUserOnTheAppsRecordsAndTheirHistory(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	app := exec(t, w.db, `INSERT INTO apps (space_id, name, definition) VALUES (?, 'Expenses', '{}')`, w.team.ID)
	exec(t, w.db, `INSERT INTO records (collection_id, data, declared, created_by, updated_by, deleted_by, deleted_at, created_via, updated_via, deleted_via)
		SELECT c.id, '{}', c.version, ?, ?, ?, '2026-01-01T00:00:00.000Z', 'app', 'app', 'app' FROM record_collections c WHERE c.app_id = ? AND c.name = 'records'`,
		w.leaver, w.leaver, w.leaver, app)
	row := int64(w.count(`SELECT max(id) FROM records`))
	exec(t, w.db, `INSERT INTO record_history (record_id, collection_id, op, data, version, created_by, actor, via)
		SELECT id, collection_id, 'create', '{}', 1, ?, ?, 'app' FROM records WHERE id = ?`, w.leaver, w.leaver, row)
	naming := `SELECT (SELECT count(*) FROM records WHERE ? IN (created_by, updated_by, deleted_by)) +
		(SELECT count(*) FROM record_history WHERE ? IN (created_by, actor))`
	if n := w.count(naming, w.leaver, w.leaver); n != 2 {
		t.Fatalf("the leaver is credited %d times before the purge", n)
	}
	w.deleteAccount()
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}
	if n := w.count(naming, w.leaver, w.leaver); n != 0 {
		t.Fatalf("the leaver is still credited %d times", n)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM records WHERE id = ?) + (SELECT count(*) FROM record_history WHERE record_id = ?)`, row, row); n != 2 {
		t.Fatalf("the record and its history: %d rows, want 2", n)
	}
}
