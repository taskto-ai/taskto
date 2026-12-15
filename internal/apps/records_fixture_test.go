package apps

import "database/sql"

type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertAppRecord(x sqlExecer, appID int64, data string, createdBy, updatedBy, deletedAt any) error {
	_, err := x.Exec(`INSERT INTO records (collection_id, data, declared, created_by, created_via, updated_by, updated_via, deleted_at, deleted_via)
		SELECT c.id, ?, c.version, ?, 'app', ?, CASE WHEN ? IS NULL THEN NULL ELSE 'app' END, ?, CASE WHEN ? IS NULL THEN NULL ELSE 'app' END
		FROM record_collections c WHERE c.app_id = ? AND c.name = 'records'`,
		data, createdBy, updatedBy, updatedBy, deletedAt, deletedAt, appID)
	return err
}

func (f *remindFX) insertRecord(appID int64, data string, by int64) {
	f.e.t.Helper()
	if err := insertAppRecord(f.e.db, appID, data, by, by, nil); err != nil {
		f.e.t.Fatal(err)
	}
}
