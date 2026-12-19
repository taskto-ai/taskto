package scimgroups

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestMappingListsAreNeverNil(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	empty, err := New(sqlDB, nil, nil).Mappings(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	if _, err := sqlDB.Exec(`INSERT INTO users (email, name, password_hash) VALUES ('a@example.test', 'A', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO workspaces (name, created_by) VALUES ('W', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (1, 'G')`); err != nil {
		t.Fatal(err)
	}
	one, err := New(sqlDB, nil, nil).Mappings(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, one)
	if len(one.Groups) != 1 || one.Groups[0].Role != nil {
		t.Fatalf("mappings: %+v", one)
	}
}
