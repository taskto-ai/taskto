package agentprivate

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestMarkListsAreNeverNil(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var user, workspace, space, generation int64
	if err := sqlDB.QueryRow(`INSERT INTO users (email, name, password_hash) VALUES ('a@example.com', 'A', 'x') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`INSERT INTO workspaces (name) VALUES ('W') RETURNING id`).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, workspace, user); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`SELECT id, generation FROM spaces WHERE workspace_id = ? AND owner_id = ?`, workspace, user).Scan(&space, &generation); err != nil {
		t.Fatal(err)
	}
	service := New(sqlDB, access.New(sqlDB, nil))
	list, err := service.List(ctx, access.Space{ID: space, WorkspaceID: workspace, Generation: generation}, user)
	if err != nil || len(list.Paths) != 0 {
		t.Fatalf("%v, %v", list, err)
	}
	nonnull.Require(t, list)
}
