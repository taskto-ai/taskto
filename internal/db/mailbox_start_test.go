package db

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMailboxStartMigrationBoundsMailboxesWithoutACursor(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_mailbox_start.sql")); err != nil {
		t.Fatal(err)
	}
	const changed = "2026-03-01T10:00:00.000Z"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO workspaces (id, name) VALUES (1, 'One')`)
	for i, provider := range []string{"email_imap", "email_imap", "stripe"} {
		exec(`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies, updated_at)
			VALUES (?1, 1, ?2, ?3, 'n' || ?1, 'N', 'live', 100, '["EUR"]', ?4)`, i+1, strings.Repeat(strconv.Itoa(i), 32), provider, changed)
	}
	exec(`INSERT INTO integration_cursors (integration_id, uidvalidity, next_uid, version, updated_at) VALUES (2, 7, 40, 3, ?)`, changed)
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	since := func(id int) string {
		t.Helper()
		var v string
		if err := sqlDB.QueryRowContext(ctx, `SELECT coalesce(mailbox_since, '') FROM integrations WHERE id = ?`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if since(1) != changed || since(2) != "" || since(3) != "" {
		t.Fatalf("since: never read %q, read %q, payments %q", since(1), since(2), since(3))
	}
	var next int
	var catching bool
	if err := sqlDB.QueryRowContext(ctx, `SELECT next_uid, start_at IS NOT NULL FROM integration_cursors WHERE integration_id = 2`).Scan(&next, &catching); err != nil || next != 40 || catching {
		t.Fatalf("the cursor changed: %d %v %v", next, catching, err)
	}
	const later = "2026-04-01T10:00:00.000Z"
	exec(`UPDATE integrations SET disabled_at = ?1, updated_at = ?1 WHERE id IN (1, 2)`, later)
	exec(`UPDATE integrations SET settings = '{"a":"b"}', updated_at = ? WHERE id IN (2, 3)`, later)
	if since(1) != changed || since(2) != later || since(3) != "" {
		t.Fatalf("after changes: switched off %q, settings %q, payments %q", since(1), since(2), since(3))
	}
}
