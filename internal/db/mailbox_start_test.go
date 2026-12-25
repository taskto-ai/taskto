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
	var next, caughtUp, approvals int
	if err := sqlDB.QueryRowContext(ctx, `SELECT c.next_uid, c.caught_up_approval, i.mail_approvals FROM integration_cursors c JOIN integrations i ON i.id = c.integration_id WHERE i.id = 2`).Scan(&next, &caughtUp, &approvals); err != nil || next != 40 || caughtUp != 1 || approvals != 2 {
		t.Fatalf("the cursor changed: %d, %d of %d, %v", next, caughtUp, approvals, err)
	}
	const later = "2026-04-01T10:00:00.000Z"
	mailbox := func() (cursor bool, revision int) {
		t.Helper()
		if err := sqlDB.QueryRowContext(ctx, `SELECT mailbox_revision, EXISTS (SELECT 1 FROM integration_cursors WHERE integration_id = 2) FROM integrations WHERE id = 2`).Scan(&revision, &cursor); err != nil {
			t.Fatal(err)
		}
		return cursor, revision
	}
	_, before := mailbox()
	exec(`UPDATE integrations SET disabled_at = ?1, updated_at = ?1 WHERE id IN (1, 2)`, later)
	exec(`UPDATE integrations SET settings = '{"smtp_host":"smtp.example.com"}', updated_at = ? WHERE id IN (1, 2)`, later)
	if cursor, revision := mailbox(); !cursor || revision != before+2 || since(1) != changed || since(2) != "" {
		t.Fatalf("switched off and reply settings: cursor %v, revision %d after %d, since %q and %q", cursor, revision, before, since(1), since(2))
	}
	for _, key := range []string{"host", "port", "username", "folder"} {
		exec(`UPDATE integrations SET mailbox_since = NULL WHERE id IN (2, 3)`)
		exec(`INSERT OR IGNORE INTO integration_cursors (integration_id, uidvalidity, next_uid, version, updated_at) VALUES (2, 7, 40, 3, ?)`, changed)
		_, before := mailbox()
		exec(`UPDATE integrations SET settings = json_set(settings, '$.' || ?, 'other'), updated_at = ? WHERE id IN (2, 3)`, key, later)
		if cursor, revision := mailbox(); cursor || revision != before+1 || since(2) != later || since(3) != "" {
			t.Fatalf("another %s: cursor %v, revision %d after %d, since %q, payments %q", key, cursor, revision, before, since(2), since(3))
		}
	}
}
