package db

import (
	"path/filepath"
	"testing"
)

func TestARoutinesPausedReasonIsKeptAndTakesARestore(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 407)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'ann@example.com', 'N', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'member')`,
		`INSERT INTO routines (id, workspace_id, owner_id, title, prompt, calendar, notify, paused_at, paused_reason) VALUES
			(1, 1, 1, 'a', 'p', '{}', 'agent', NULL, ''), (2, 1, 1, 'b', 'p', '{}', 'agent', 'x', 'calls'),
			(3, 1, 1, 'c', 'p', '{}', 'agent', 'x', 'failures'), (4, 1, 1, 'd', 'p', '{}', 'agent', 'x', 'admin')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	newer := upTo(t, 411)
	const name = "0408_routine_restore_pause.sql"
	pause := newer[name]
	delete(newer, name)
	if _, err := migrate(ctx, sqlDB, newer); err != nil {
		t.Fatal(err)
	}
	newer[name] = pause
	if applied, err := migrate(ctx, sqlDB, newer); err != nil || len(applied) != 1 || applied[0] != name {
		t.Fatalf("on a database with newer migrations %v were applied, %v", applied, err)
	}
	var got string
	if err := sqlDB.QueryRowContext(ctx, `SELECT group_concat(id || paused_reason, ' ' ORDER BY id) FROM routines WHERE version = 1`).Scan(&got); err != nil || got != "1 2calls 3failures 4admin" {
		t.Fatalf("reasons = %q, %v", got, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE routines SET paused_reason = 'restore' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE routines SET paused_reason = 'other' WHERE id = 1`); err == nil {
		t.Fatal("an unknown reason was stored")
	}
}
