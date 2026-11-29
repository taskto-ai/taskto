package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationSecretNamesMigrationKeepsEverySecret(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_integration_secret_names.sql")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
			VALUES (7, 1, '` + strings.Repeat("a", 32) + `', 'stripe', 'shop', 'Shop', 'test', 100, '["EUR"]'),
			(8, 1, '` + strings.Repeat("b", 32) + `', 'square', 'till', 'Till', 'test', 100, '["USD"]')`,
		`INSERT INTO integration_secrets (integration_id, name, sealed, set_at, expires_at, fingerprint) VALUES
			(7, 'api_key', x'0102', '2026-01-01T00:00:00.000Z', NULL, NULL),
			(7, 'webhook_secret', x'0304', '2026-01-02T00:00:00.000Z', NULL, randomblob(32)),
			(7, 'webhook_secret_previous', x'0506', '2026-01-03T00:00:00.000Z', '2026-02-01T00:00:00.000Z', randomblob(32)),
			(8, 'api_key', x'0708', '2026-01-04T00:00:00.000Z', NULL, NULL)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	dump := func() string {
		t.Helper()
		var out string
		if err := sqlDB.QueryRowContext(ctx, `SELECT group_concat(integration_id || ':' || name || ':' || hex(sealed) || ':' || set_at || ':' ||
			coalesce(expires_at, '-') || ':' || coalesce(hex(fingerprint), '-'), '|') FROM
			(SELECT * FROM integration_secrets ORDER BY integration_id, name)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := dump()
	if strings.Count(before, "|") != 3 {
		t.Fatalf("fixture: %s", before)
	}

	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	if after := dump(); after != before {
		t.Fatalf("the secrets changed:\n before %s\n after  %s", before, after)
	}
	var integrations int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM integrations`).Scan(&integrations); err != nil || integrations != 2 {
		t.Fatalf("integrations after the migration = %d, %v", integrations, err)
	}

	insert := func(name string) error {
		_, err := sqlDB.ExecContext(ctx, `INSERT INTO integration_secrets (integration_id, name, sealed) VALUES (8, ?, x'00')`, name)
		return err
	}
	if err := insert("client_secret"); err != nil {
		t.Fatalf("a client secret was refused: %v", err)
	}
	for _, bad := range []string{"", "Client", "1abc", "a-b", "a b", strings.Repeat("a", 41)} {
		if err := insert(bad); err == nil {
			t.Errorf("the name %q was accepted", bad)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE integration_secrets SET name = 'api_key_2' WHERE integration_id = 8 AND name = 'api_key'`); err == nil {
		t.Error("a secret's name changed: the trigger was lost with the rebuilt table")
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE integration_secrets SET integration_id = 7 WHERE integration_id = 8 AND name = 'client_secret'`); err == nil {
		t.Error("a secret moved to another integration: the trigger was lost with the rebuilt table")
	}

	var indexes int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'integration_secrets'
		AND name IN ('integration_secrets_by_fingerprint', 'integration_secrets_unfingerprinted')`).Scan(&indexes); err != nil || indexes != 2 {
		t.Fatalf("indexes after the rebuild = %d, %v", indexes, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM integrations WHERE id = 8`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM integration_secrets WHERE integration_id = 8`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("secrets of a removed integration = %d, %v: the cascade was lost", left, err)
	}
}
