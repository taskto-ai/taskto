package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordstore"
)

func TestTheServersRecordStoreCountsTowardTheStorageQuota(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var user, ws, space, generation int64
	for _, step := range []struct {
		q   string
		out *int64
	}{
		{`INSERT INTO users (email, name, password_hash) VALUES ('a@example.com', 'A', 'x') RETURNING id`, &user},
		{`INSERT INTO workspaces (name) VALUES ('W') RETURNING id`, &ws},
	} {
		if err := sqlDB.QueryRow(step.q).Scan(step.out); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sqlDB.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, ws, user); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`SELECT id, generation FROM spaces WHERE workspace_id = ? AND owner_id = ?`, ws, user).Scan(&space, &generation); err != nil {
		t.Fatal(err)
	}
	quotas := quota.New(sqlDB, quota.Limits{Workspace: 1 << 20}, nil)
	store := newRecordStore(sqlDB, access.New(sqlDB, nil), quotas, recordstore.Limits{RecordBytes: 2048, PageSize: 7})
	if got := store.Limits(); got.RecordBytes != 2048 || got.PageSize != 7 {
		t.Fatalf("the server's record store limits: %+v", got)
	}
	at := recordstore.Place{Space: access.Space{ID: space, WorkspaceID: ws, Generation: generation}}
	if _, err := store.Declare(ctx, user, at, "notes", recordstore.Declaration{Scope: access.ScopeAll, Fields: map[string]recordstore.Field{"text": {Type: recordstore.String}}}); err != nil {
		t.Fatal(err)
	}
	quotas.SetLimits(quota.Limits{Workspace: 1})
	_, err = store.Records().Create(ctx, recordstore.Actor{ID: user, Via: recordstore.ViaAgent}, at, "notes", map[string]any{"text": "x"}, "")
	if !errors.Is(err, quota.ErrExceeded) {
		t.Fatalf("a create over the quota through the server's record store: %v", err)
	}
}
