package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationMessagesAreOnePerProviderIdAndFollowTheirIntegration(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
			VALUES (7, 1, '` + strings.Repeat("a", 32) + `', 'inbox', 'inbox', 'Inbox', 'live', 1, '["XXX"]')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	insert := `INSERT INTO integration_messages (integration_id, provider_message_id, source, channel, thread_key, from_address, body, occurred_at)
		VALUES (7, ?, 'webhook', 'email', 't', 'a@example.test', 'hi', '2030-01-01T00:00:00.000Z')`
	if _, err := sqlDB.ExecContext(ctx, insert, "m-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, insert, "m-1"); err == nil {
		t.Fatal("a provider message id was stored twice for one integration")
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO integration_messages (integration_id, provider_message_id, source, channel, thread_key, from_address, occurred_at)
		VALUES (7, 'm-2', 'webhook', 'sms', 't', 'a@example.test', '2030-01-01T00:00:00.000Z')`); err == nil {
		t.Fatal("a channel outside the closed list was stored")
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE integration_messages SET state = 'applied'`); err == nil {
		t.Fatal("a finished message kept its text")
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE integration_messages SET state = 'applied', from_address = NULL, from_name = NULL, subject = NULL, body = NULL`); err != nil {
		t.Fatalf("a finished message without text was refused: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM integrations WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM integration_messages`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("messages left after their integration was removed: %d, %v", left, err)
	}
}
