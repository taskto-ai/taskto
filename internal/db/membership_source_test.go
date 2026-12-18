package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMembershipSourceDefaultsToManualForOldAndNewRows(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, migrationsBefore(t, "_membership_source.sql")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (10, 1, 'shared', 'Team')`,
		`INSERT INTO space_members (space_id, user_id, role) VALUES (10, 1, 'editor')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 2, 'member')`,
		`INSERT INTO space_members (space_id, user_id, role) VALUES (10, 2, 'viewer')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var members, spaceMembers, manualMembers, manualSpaceMembers int
	if err := sqlDB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM memberships), (SELECT count(*) FROM space_members),
		(SELECT count(*) FROM memberships WHERE source = 'manual'), (SELECT count(*) FROM space_members WHERE source = 'manual')`).
		Scan(&members, &spaceMembers, &manualMembers, &manualSpaceMembers); err != nil {
		t.Fatal(err)
	}
	if members != 2 || manualMembers != 2 || spaceMembers != 2 || manualSpaceMembers != 2 {
		t.Fatalf("memberships %d (%d manual), space members %d (%d manual); want 2 manual of 2 each", members, manualMembers, spaceMembers, manualSpaceMembers)
	}
}

func TestMembershipSourceIsAClosedList(t *testing.T) {
	ctx := context.Background()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (10, 1, 'shared', 'Team')`,
		`INSERT INTO space_members (space_id, user_id, role) VALUES (10, 1, 'editor')`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"scim", "manual"} {
		if _, err := sqlDB.ExecContext(ctx, `UPDATE memberships SET source = ?`, source); err != nil {
			t.Errorf("memberships refused %q: %v", source, err)
		}
		if _, err := sqlDB.ExecContext(ctx, `UPDATE space_members SET source = ?`, source); err != nil {
			t.Errorf("space_members refused %q: %v", source, err)
		}
	}
	for _, source := range []string{"", "ldap", "SCIM", "idp"} {
		if _, err := sqlDB.ExecContext(ctx, `UPDATE memberships SET source = ?`, source); err == nil {
			t.Errorf("memberships accepted %q", source)
		}
		if _, err := sqlDB.ExecContext(ctx, `UPDATE space_members SET source = ?`, source); err == nil {
			t.Errorf("space_members accepted %q", source)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE memberships SET source = NULL`); err == nil {
		t.Error("memberships accepted a null source")
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE space_members SET source = NULL`); err == nil {
		t.Error("space_members accepted a null source")
	}
}
