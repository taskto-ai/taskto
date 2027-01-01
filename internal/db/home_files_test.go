package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestHomeFilesMigrationPreservesSelections(t *testing.T) {
	ctx := context.Background()
	database := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, database, migrationsBefore(t, "_home_files.sql")); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, name, email, password_hash) VALUES (1, 'Owner', 'owner@example.test', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'Workspace')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO home_built_ins VALUES (1, 1, 'conversations'), (1, 1, 'resume')`,
	} {
		if _, err := database.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO home_built_ins VALUES (1, 1, 'files')`); err != nil {
		t.Fatal(err)
	}
	var kinds string
	if err := database.QueryRow(`SELECT group_concat(kind ORDER BY kind) FROM home_built_ins
		WHERE workspace_id = 1 AND user_id = 1`).Scan(&kinds); err != nil || kinds != "conversations,files,resume" {
		t.Fatalf("Home selections after upgrade = %q, %v", kinds, err)
	}
}
