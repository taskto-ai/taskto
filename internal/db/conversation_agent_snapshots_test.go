package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileTableOnlyServerRefusesSavedSkillSelections(t *testing.T) {
	ctx := t.Context()
	d := open(t, filepath.Join(t.TempDir(), FileName))
	older := migrationsBefore(t, "_conversation_agent_snapshots.sql")
	if _, err := migrate(ctx, d, older); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate(ctx, d, older); err == nil || !strings.Contains(err.Error(), "which this binary doesn't know") {
		t.Fatalf("expected refusal by the server without selection enforcement, got %v", err)
	}
}
