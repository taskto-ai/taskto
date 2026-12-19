package db_test

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestUsageRowsBeforePartialFlagsKeepTheirCountsAndAreNotPartial(t *testing.T) {
	sqlDB := olderDatabase(t, 309,
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, input_tokens, output_tokens, cache_read_tokens, turns) VALUES (1, 1, '2026-12-01', 'agent', 'p', 'm', 12, 7, 5, 3)`,
	)
	if _, err := dbtest.Migrate(t.Context(), sqlDB); err != nil {
		t.Fatal(err)
	}
	var input, read, inPartial, outPartial, readPartial, writePartial int64
	err := sqlDB.QueryRowContext(t.Context(), `SELECT input_tokens, cache_read_tokens, input_partial, output_partial, cache_read_partial, cache_write_partial FROM agent_usage_daily WHERE user_id = 1`).
		Scan(&input, &read, &inPartial, &outPartial, &readPartial, &writePartial)
	if err != nil || input != 12 || read != 5 || inPartial+outPartial+readPartial+writePartial != 0 {
		t.Fatalf("migrated row = %d %d %d %d %d %d, %v", input, read, inPartial, outPartial, readPartial, writePartial, err)
	}
	if _, err := sqlDB.ExecContext(t.Context(), `UPDATE agent_usage_daily SET input_partial = 2`); err == nil {
		t.Fatal("a partial flag other than 0 or 1 was stored")
	}
}
