package publish

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
)

func TestPublicationListsAreNeverNil(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var workspace, space int64
	if err := d.QueryRow(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, workspace).Scan(&space); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO users (id, email, name, password_hash) VALUES (1, 'admin@example.com', 'Admin', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, 1, 'admin')`, workspace); err != nil {
		t.Fatal(err)
	}
	svc := New(d, access.New(d, nil), nil, key, "https://example.test")

	inSpace, err := svc.List(ctx, 1, access.Space{ID: space, WorkspaceID: workspace})
	if err != nil || len(inSpace.Publications) != 0 {
		t.Fatalf("%v, %v", inSpace, err)
	}
	nonnull.Require(t, inSpace)
	all, err := svc.ListWorkspace(ctx, 1, workspace)
	if err != nil || len(all.Publications) != 0 {
		t.Fatalf("%v, %v", all, err)
	}
	nonnull.Require(t, all)
	if !all.Available {
		t.Fatal("configured public address should be available")
	}
	withoutAddress := New(d, access.New(d, nil), nil, key, "")
	all, err = withoutAddress.ListWorkspace(ctx, 1, workspace)
	if err != nil || all.Available {
		t.Fatalf("missing public address: %+v, %v", all, err)
	}
}
