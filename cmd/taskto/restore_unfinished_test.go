package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
)

func TestARestoreEndsTheCodingChildThatRanWhenTheBackupWasTaken(t *testing.T) {
	dir, _ := removalsDataDir(t)
	d, err := db.Open(t.Context(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO conversations (id, owner_id, workspace_id, agent_id, usage_mark) SELECT 900, user_id, workspace_id, 900, 0 FROM memberships LIMIT 1;
		INSERT INTO spaces (id, workspace_id, kind, name) SELECT 900, workspace_id, 'shared', 'Work' FROM conversations WHERE id = 900;
		INSERT INTO conversation_children (id, parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort, state)
			SELECT 900, c.id, c.owner_id, c.workspace_id, c.agent_id, 'one', x'00', s.id, s.generation, '', 'Fix', 'fix it', 'cli-claude', 'default', '', 'running'
			FROM conversations c, spaces s WHERE c.id = 900 AND s.id = 900`); err != nil {
		t.Fatal(err)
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
	var state, result string
	if err := restoredDB(t, restored).QueryRow(`SELECT state, result FROM conversation_children WHERE id = 900`).Scan(&state, &result); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || result != "effects_unknown" {
		t.Fatalf("the restored coding child is %s with result %q", state, result)
	}
}
