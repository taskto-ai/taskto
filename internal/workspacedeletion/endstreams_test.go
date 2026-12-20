package workspacedeletion

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestARequestEndsTheStreamsOfTheWorkspaceAndOfItsSpaces(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var workspace, space int64
	if err := sqlDB.QueryRow(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, workspace).Scan(&space); err != nil {
		t.Fatal(err)
	}
	var workspaces, spaces []int64
	svc := New(sqlDB, 0).
		OnSuspendedWorkspace(func(w int64) { workspaces = append(workspaces, w) }).
		OnSuspended(func(s int64) { spaces = append(spaces, s) })
	svc.endStreams(ctx, workspace)
	if !slices.Equal(workspaces, []int64{workspace}) || !slices.Equal(spaces, []int64{space}) {
		t.Fatalf("ended workspaces %v and spaces %v, want %d and %d", workspaces, spaces, workspace, space)
	}
}
