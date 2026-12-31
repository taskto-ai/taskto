package server

import (
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/memory"
)

func TestAPersonsNotesAreInTheirOwnExportOnly(t *testing.T) {
	s := exportStack(t, nil, nil)
	note := func(workspace, user int64, text string) {
		s.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, ?)`, workspace, user, text)
	}
	s.exec(`INSERT INTO memory_settings (workspace_id, user_id, enabled) VALUES (?, ?, 1)`, s.one, s.bob.id)
	note(s.one, s.bob.id, "Bob prefers tables")
	note(s.one, s.alice.id, "Alice prefers lists")
	note(s.two, s.alice.id, "Alice elsewhere")

	files := unzip(t, s.export(s.bob.cookie, s.one))
	var kept memory.Memory
	if err := json.Unmarshal(files["memory.json"], &kept); err != nil {
		t.Fatal(err)
	}
	if !kept.Enabled || len(kept.Notes) != 1 || kept.Notes[0].Text != "Bob prefers tables" {
		t.Fatalf("exported %+v", kept)
	}
	var manifest struct {
		Counts map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil || manifest.Counts["memory_notes"] != 1 {
		t.Fatalf("manifest %+v, %v", manifest, err)
	}
	for name := range unzip(t, s.workspaceExport(s.alice.cookie, s.one)) {
		if name == "memory.json" {
			t.Fatal("a workspace export holds a person's notes")
		}
	}
}
