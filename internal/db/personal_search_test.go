package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPersonalFilesMigrationRemovesTheirOldIndexRowsAndKeepsWikiAssets(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_personal_files_search.sql")); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO users (id, name, email, password_hash) VALUES (1, 'Owner', 'owner@example.com', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'Wiki')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (5, 1, 'shared', 'Team')`,
		`INSERT INTO search_docs (id, space_id, path, version, markdown, title) VALUES
			(10, 1, 'attachments/2026-12-06/report.md', 'v', 1, 'Legacy'),
			(11, 1, 'attachments/.personal/report.md', 'v', 1, 'Upload'),
			(12, 1, 'attachments/assets/manual.md', 'v', 1, 'Wiki asset'),
			(13, 5, 'attachments/2026-12-06/report.md', 'v', 1, 'Team asset')`,
		`INSERT INTO search_fts (rowid, path, title, body) SELECT id, path, title, title FROM search_docs`,
		`INSERT INTO search_chunks (doc_id, seq, text, vector) SELECT id, 0, title, x'0102' FROM search_docs`,
	} {
		if _, err := sqlDB.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT group_concat(id, ',') FROM (SELECT id FROM search_docs ORDER BY id)`,
		`SELECT group_concat(rowid, ',') FROM (SELECT rowid FROM search_fts ORDER BY rowid)`,
		`SELECT group_concat(doc_id, ',') FROM (SELECT doc_id FROM search_chunks ORDER BY doc_id)`,
	} {
		var rows string
		if err := sqlDB.QueryRowContext(ctx, q).Scan(&rows); err != nil || rows != "12,13" {
			t.Fatalf("index rows = %q, err = %v", rows, err)
		}
	}
}
