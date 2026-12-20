package workspacedirectory

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func fieldNames(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		out = append(out, t.Field(i).Tag.Get("json"))
	}
	return out
}

func TestTheReplyHasNoFieldBeyondTheListedOnes(t *testing.T) {
	if got, want := fieldNames(reflect.TypeFor[Entry]()), []string{"id", "name", "created_at", "is_setup", "members", "shared_spaces", "deletion"}; !reflect.DeepEqual(got, want) {
		t.Errorf("an entry has fields %v, want %v", got, want)
	}
	if got, want := fieldNames(reflect.TypeFor[PendingDeletion]()), []string{"state", "purge_after"}; !reflect.DeepEqual(got, want) {
		t.Errorf("a pending deletion has fields %v, want %v", got, want)
	}
	if got, want := fieldNames(reflect.TypeFor[Directory]()), []string{"workspaces"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the directory has fields %v, want %v", got, want)
	}
}

func TestALeftoverRequestOfAnEarlierWorkspaceWithTheSameIDShowsNoDeletion(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO workspaces (id, name, is_setup, created_at) VALUES (1, 'One', 1, '2026-12-01T09:00:00.000Z')`)
	exec(`INSERT INTO workspaces (id, name, is_setup, created_at) VALUES (2, 'Two', 0, '2026-12-02T09:00:00.000Z')`)
	exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		VALUES (2, '2026-12-02T09:00:00.000Z', '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z')`)
	s := New(d)
	deletionOf := func(name string) *PendingDeletion {
		t.Helper()
		got, err := s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range got.Workspaces {
			if e.Name == name {
				return e.Deletion
			}
		}
		t.Fatalf("no workspace %q in %+v", name, got)
		return nil
	}
	if got := deletionOf("Two"); got == nil || got.State != "requested" {
		t.Fatalf("a pending request shows %+v", got)
	}
	exec(`DELETE FROM workspaces WHERE id = 2`)
	exec(`INSERT INTO workspaces (id, name, is_setup, created_at) VALUES (2, 'Reused', 0, '2026-12-15T09:00:00.000Z')`)
	if got := deletionOf("Reused"); got != nil {
		t.Fatalf("a workspace that reuses the id shows the earlier one's request %+v", got)
	}
}
