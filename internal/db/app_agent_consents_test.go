package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestAConsentIsRemovedWithItsAppAndWithItsPerson(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO apps (id, space_id, name, definition) VALUES (1, 1, 'One', '{}'), (2, 1, 'Two', '{}')`,
		`INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES
			(1, 1, 'p', 'm', '2026-01-01T00:00:00.000Z'), (1, 2, 'p', 'm', '2026-01-01T00:00:00.000Z'), (2, 2, 'p', 'm', '2026-01-01T00:00:00.000Z')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func() (n int) {
		if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM app_agent_consents`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES (1, 1, 'q', 'n', 'x')`); err == nil {
		t.Fatal("a second consent for the same app and person was admitted")
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES (2, 1, '', 'n', 'x')`); err == nil {
		t.Fatal("a consent with no provider was admitted")
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM apps WHERE id = 1`); err != nil || count() != 1 {
		t.Fatalf("after deleting an app: %d consents, %v", count(), err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = 2`); err != nil || count() != 0 {
		t.Fatalf("after deleting a person: %d consents, %v", count(), err)
	}
}
