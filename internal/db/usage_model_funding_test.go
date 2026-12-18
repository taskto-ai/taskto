package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestUsageRowsBeforeModelAndFundingKeepTheirCountsAndGainUnknownDimensions(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 302)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, input_tokens, output_tokens, turns) VALUES (1, 1, '2026-12-01', 'agent', 'provider-a', 12, 7, 3)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var model, funding string
	var input, output, turns int64
	var read, write sql.NullInt64
	err := sqlDB.QueryRowContext(ctx, `SELECT model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns FROM agent_usage_daily WHERE user_id = 1`).
		Scan(&model, &funding, &input, &output, &read, &write, &turns)
	if err != nil {
		t.Fatal(err)
	}
	if model != "" || funding != "" || input != 12 || output != 7 || turns != 3 || read.Valid || write.Valid {
		t.Fatalf("migrated row = %q %q %d %d %v %v %d, want the counts kept and the new dimensions unknown, never zero", model, funding, input, output, read, write, turns)
	}
}
