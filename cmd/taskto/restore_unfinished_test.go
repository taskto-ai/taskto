package main

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
)

const (
	unfinishedChild = `INSERT INTO conversations (id, owner_id, workspace_id, agent_id, usage_mark) SELECT 900, user_id, workspace_id, 900, 0 FROM memberships LIMIT 1;
		INSERT INTO spaces (id, workspace_id, kind, name) SELECT 900, workspace_id, 'shared', 'Work' FROM conversations WHERE id = 900;
		INSERT INTO conversation_children (id, parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort, state)
			SELECT 900, c.id, c.owner_id, c.workspace_id, c.agent_id, 'one', x'00', s.id, s.generation, '', 'Fix', 'fix it', 'cli-claude', 'default', '', 'running'
			FROM conversations c, spaces s WHERE c.id = 900 AND s.id = 900`
	unfinishedRun = `INSERT INTO routines (id, workspace_id, owner_id, title, prompt, calendar, provider, model_id, cli_account, notify)
			VALUES (1, 1, 1, 'Report', 'Write it.', '{"days":["mon"],"at":"08:00","time_zone":"UTC"}', 'cli-codex', 'default', 'codex.1', 'on_error');
		INSERT INTO routine_runs (routine_id, occurrence, state, started_at, acceptance) VALUES (1, 'routine:1:1', 'starting', '2026-01-01T00:00:00.000Z', 'accepted')`
)

func restoredWith(t *testing.T, unfinished ...string) *sql.DB {
	t.Helper()
	dir, _ := removalsDataDir(t)
	d, err := db.Open(t.Context(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range unfinished {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	archive, env := archiveOfDir(t, dir)
	restored := filepath.Join(t.TempDir(), "restored")
	var stderr bytes.Buffer
	if err := runRestore(t.Context(), []string{"-without-removals-log", "-data-dir", restored, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	return restoredDB(t, restored)
}

func endedAs(t *testing.T, d *sql.DB, query, want string) {
	t.Helper()
	var state, why string
	if err := d.QueryRow(query).Scan(&state, &why); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || why != want {
		t.Fatalf("restored as %s with %q", state, why)
	}
}

func childEnded(t *testing.T, d *sql.DB) {
	t.Helper()
	endedAs(t, d, `SELECT state, result FROM conversation_children WHERE id = 900`, "effects_unknown")
}

func runEnded(t *testing.T, d *sql.DB) {
	t.Helper()
	endedAs(t, d, `SELECT state, error_code FROM routine_runs`, "routine_effects_unknown")
}

func TestARestoreEndsTheCodingChildThatRanWhenTheBackupWasTaken(t *testing.T) {
	childEnded(t, restoredWith(t, unfinishedChild))
}

func TestARestoreEndsTheRunsOfRoutinesOnACodingAgent(t *testing.T) {
	runEnded(t, restoredWith(t, unfinishedRun))
}

func TestOneRestoreEndsTheUnfinishedWorkOfEveryKind(t *testing.T) {
	d := restoredWith(t, unfinishedChild, unfinishedRun)
	childEnded(t, d)
	runEnded(t, d)
}
