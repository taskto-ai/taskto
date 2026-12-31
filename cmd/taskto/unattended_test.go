package main

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestTheServerFollowsTheUnattendedTurnsItFindsAtItsStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, launches, state, created_at)
		VALUES ('gone', '1', 'c1-t1', 1, 1, 1, 'claude', 'default', 'claude.1', 1, 1, 'started', 1)`); err != nil {
		t.Fatal(err)
	}
	_, done := startRunIn(t, ctx, dir)
	var state, reason string
	waitFor(t, "the server to follow the turn", func() bool {
		if err := d.QueryRow(`SELECT state, stop_reason FROM unattended_turns`).Scan(&state, &reason); err != nil {
			t.Fatal(err)
		}
		return reason != ""
	})
	if state != "started" {
		t.Fatalf("with coding agents off the turn is %s, and its stop is no longer owed", state)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
