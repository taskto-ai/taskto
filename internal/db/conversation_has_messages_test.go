package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestHasMessagesIsBackfilledForConversationsThatWereUsed(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 144)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, 2, 'member')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title, created_at, updated_at, usage_mark) VALUES
			(1, 1, 1, 101, '', '2026-12-01T10:00:00.000Z', '2026-12-01T10:00:00.000Z', 0),
			(2, 1, 1, 102, '', '2026-12-01T10:00:00.000Z', '2026-12-01T10:05:00.000Z', 0),
			(3, 1, 1, 103, 'Plans', '2026-12-01T10:00:00.000Z', '2026-12-01T10:00:00.000Z', 0),
			(4, 1, 1, 104, '', '2026-12-01T10:00:00.000Z', '2026-12-01T10:00:00.000Z', 0)`,
		`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (4, 2, 'viewer')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	want := map[int]int{1: 0, 2: 1, 3: 1, 4: 1}
	for id, has := range want {
		var got int
		if err := sqlDB.QueryRowContext(ctx, `SELECT has_messages FROM conversations WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != has {
			t.Fatalf("conversation %d has_messages = %d, want %d", id, got, has)
		}
	}
}
