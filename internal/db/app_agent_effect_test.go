package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTheAgentEffectMigrationKeepsEntriesSequenceAndPaymentReferences(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_app_agent_effect.sql")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'Team')`,
		`INSERT INTO apps (id, space_id, name, definition) VALUES (1, 1, 'Invoices', '{}')`,
		`INSERT INTO app_rows (id, app_id, data, created_by) VALUES (1, 1, '{}', 1)`,
		`INSERT INTO app_operations (id, app_id, user_id, operation, action, request_hash, record_id) VALUES (1, 1, 1, 'op-0000001', 'send', 'h', 1)`,
		`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
			VALUES (1, 1, lower(hex(randomblob(16))), 'stripe', 'main', 'main', 'test', 1000, '["EUR"]')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for i := 1; i <= 9; i++ {
		kind := "create_card"
		if i == 4 || i == 6 {
			kind = "create_payment_link"
		}
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_effects (id, app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, state, next_attempt_at)
			VALUES (?, 1, 1, ?, ?, 1, 1, 1, 'update', '{"title":"t"}', 'done', '2026-01-01T00:00:00.000Z')`, i, i, kind); err != nil {
			t.Fatal(err)
		}
	}
	for i, effect := range []int{4, 6} {
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO integration_refs (token, integration_id, app_id, record_id, slot, effect_id, amount_minor, currency)
			VALUES (?, 1, 1, 1, 'payments', ?, 1000, 'EUR')`, []string{"test-token-not-real-000000000001", "test-token-not-real-000000000002"}[i], effect); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO integration_refs (token, integration_id, app_id, record_id, slot, amount_minor, currency)
		VALUES ('test-token-not-real-000000000003', 1, 1, 1, 'payments', 1000, 'EUR')`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM app_effects WHERE id > 7`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at)
		VALUES (1, 1, 20, 'run_agent', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z')`); err == nil {
		t.Fatal("the old table admitted run_agent")
	}

	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}

	linked := func(token string) (effect any) {
		if err := sqlDB.QueryRowContext(ctx, `SELECT effect_id FROM integration_refs WHERE token = ?`, token).Scan(&effect); err != nil {
			t.Fatal(err)
		}
		return effect
	}
	if got := linked("test-token-not-real-000000000001"); got != int64(4) {
		t.Fatalf("the first reference's entry = %v, want 4", got)
	}
	if got := linked("test-token-not-real-000000000002"); got != int64(6) {
		t.Fatalf("the second reference's entry = %v, want 6", got)
	}
	if got := linked("test-token-not-real-000000000003"); got != nil {
		t.Fatalf("a reference with no entry is linked to %v", got)
	}
	var n int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM app_effects`).Scan(&n); err != nil || n != 7 {
		t.Fatalf("entries after the migration: %d, %v", n, err)
	}
	var id int64
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at)
		VALUES (1, 1, 20, 'run_agent', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z') RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("the new kind: %v", err)
	}
	if id != 10 {
		t.Fatalf("the next entry is %d: a number given before (up to 9) was given again", id)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM app_effects WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	if got := linked("test-token-not-real-000000000001"); got != nil {
		t.Fatalf("a cleaned-up entry is still linked: %v", got)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'app_effects' AND name IN ('app_effects_due', 'app_effects_by_app', 'app_effects_by_record')`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("indexes = %d, %v", n, err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'integration_refs_entries'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a leftover table of the migration: %d, %v", n, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at)
		VALUES (1, 1, 21, 'send_email', 1, 1, 1, 'update', '{}', '2026-01-01T00:00:00.000Z')`); err == nil {
		t.Fatal("an unknown kind was admitted")
	}
}

func TestAnAgentTurnIsOnePerEntryAndGoesWithItsAppAndPerson(t *testing.T) {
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
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	insert := func(effect, app, user int64, state string, conversation any) error {
		_, err := sqlDB.ExecContext(ctx, `INSERT INTO app_agent_turns (effect_id, app_id, record_id, user_id, provider, model_id, conversation_id, submission_id, state, created_at)
			VALUES (?, ?, 1, ?, 'p', 'm', ?, ?, ?, '2026-01-01T00:00:00.000Z')`, effect, app, user, conversation, conversation, state)
		return err
	}
	for _, c := range []struct {
		effect, app, user int64
		state             string
		conversation      any
	}{{1, 1, 1, "starting", nil}, {2, 1, 2, "started", 5}, {3, 2, 2, "done", 6}} {
		if err := insert(c.effect, c.app, c.user, c.state, c.conversation); err != nil {
			t.Fatal(err)
		}
	}
	if err := insert(1, 1, 1, "starting", nil); err == nil {
		t.Fatal("an entry has two turns")
	}
	if err := insert(4, 1, 1, "starting", 7); err == nil {
		t.Fatal("a turn that hasn't started has a conversation")
	}
	if err := insert(5, 1, 1, "started", nil); err == nil {
		t.Fatal("a started turn has no conversation")
	}
	if err := insert(6, 1, 1, "lost", nil); err == nil {
		t.Fatal("an unknown state was admitted")
	}
	count := func() (n int) {
		if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM app_agent_turns`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM apps WHERE id = 2`); err != nil || count() != 2 {
		t.Fatalf("after deleting an app: %d turns, %v", count(), err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = 2`); err != nil || count() != 1 {
		t.Fatalf("after deleting a person: %d turns, %v", count(), err)
	}
}
