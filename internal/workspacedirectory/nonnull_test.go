package workspacedirectory

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestDirectoryListsAreNeverNil(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	s := New(d)
	empty, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)

	if _, err := d.ExecContext(ctx, `INSERT INTO workspaces (name) VALUES ('One')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Workspaces) != 1 || got.Workspaces[0].Name != "One" {
		t.Fatalf("directory = %+v", got)
	}
	nonnull.Require(t, got)
}
