package db

import (
	"path/filepath"
	"testing"
)

func TestExistingTokensKeepConversationReadsOff(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 157)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO access_tokens (workspace_id, user_id, name, token_hash) VALUES (1, 1, 'first', 'x'), (1, 1, 'second', 'y')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	upgrade := upTo(t, 157)
	const name = "0160_token_conversation_reads.sql"
	upgrade[name] = upTo(t, 160)[name]
	if _, err := migrate(ctx, sqlDB, upgrade); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(DISTINCT scope_revision) FROM access_tokens
		WHERE read_conversations = 0 AND scope_revision <> ''`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("upgraded tokens with distinct revisions and reads off = %d, %v", count, err)
	}
}
