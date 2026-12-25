package db

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMailApprovalsAreNumberedByWhatTheLastFullPollCovers(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_mail_approval_order.sql")); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const polled = "2026-03-01T10:00:00.000Z"
	exec(`INSERT INTO workspaces (id, name) VALUES (1, 'One')`)
	exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Space')`)
	for id, provider := range map[int]string{1: "email_imap", 2: "email_imap", 3: "stripe"} {
		exec(`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
			VALUES (?1, 1, ?2, ?3, 'n' || ?1, 'N', 'live', 100, '["EUR"]')`, id, strings.Repeat(strconv.Itoa(id), 32), provider)
	}
	exec(`INSERT INTO integration_cursors (integration_id, uidvalidity, next_uid, version, caught_up_at, updated_at) VALUES (1, 7, 40, 3, ?1, '2026-03-05T10:00:00.000Z')`, polled)
	approve := func(app, integration int, status, decided string, covers any) {
		t.Helper()
		exec(`INSERT INTO apps (id, space_id, name, definition) VALUES (?1, 1, 'app ' || ?1, '{}')`, app)
		exec(`INSERT INTO app_integration_approvals (app_id, slot, kind, contract_hash, contract, status, integration_id, decided_at, covers_since)
			VALUES (?1, 'inbox', 'messages', ?2, '{}', ?3, CASE ?3 WHEN 'approved' THEN ?4 END, ?5, ?6)`,
			app, strings.Repeat("a", 64), status, integration, decided, covers)
	}
	approve(1, 1, "approved", "2026-02-01T10:00:00.000Z", nil)
	approve(2, 1, "approved", "2026-04-01T10:00:00.000Z", nil)
	approve(3, 1, "approved", "2026-04-01T10:00:00.000Z", "2026-02-01T10:00:00.000Z")
	approve(4, 2, "approved", "2026-02-01T10:00:00.000Z", nil)
	approve(5, 1, "revoked", "2026-02-01T10:00:00.000Z", nil)
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var unknown bool
	if err := sqlDB.QueryRowContext(ctx, `SELECT last_full_poll_at IS NULL FROM integration_cursors WHERE integration_id = 1`).Scan(&unknown); err != nil || !unknown {
		t.Fatalf("a partial cursor update must not count as a full poll: %v", err)
	}
	for app, want := range map[int]int{1: 1, 2: 2, 3: 1, 4: 2, 5: 0} {
		var got int
		if err := sqlDB.QueryRowContext(ctx, `SELECT coalesce(mail_approval, 0) FROM app_integration_approvals WHERE app_id = ?`, app).Scan(&got); err != nil || got != want {
			t.Errorf("app %d has number %d, want %d, %v", app, got, want, err)
		}
	}
	for integration, want := range map[int]int{1: 2, 2: 2, 3: 0} {
		var got int
		if err := sqlDB.QueryRowContext(ctx, `SELECT mail_approvals FROM integrations WHERE id = ?`, integration).Scan(&got); err != nil || got != want {
			t.Errorf("integration %d counts %d approvals, want %d, %v", integration, got, want, err)
		}
	}
}
