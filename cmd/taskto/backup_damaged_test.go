package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/knowledge"
)

func TestBackupSaysWhichRepositoryItBackedUpDamagedAndRecordsItForTheStatus(t *testing.T) {
	dir := t.TempDir()
	store := knowledge.New(dir, knowledge.Options{})
	sp := access.Space{ID: 1, WorkspaceID: 1, Kind: access.Shared, Access: access.Write}
	author := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	var version string
	for _, text := range []string{"one", "two", "three"} {
		r, err := store.Put(context.Background(), sp, "notes.md", []byte(text), version, author, "")
		if err != nil {
			t.Fatal(err)
		}
		version = r.Doc.Version
	}
	repo, err := git.PlainOpen(sp.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	parent := commit.ParentHashes[0].String()
	if err := os.Remove(filepath.Join(sp.Dir(dir), ".git", "objects", parent[:2], parent[2:])); err != nil {
		t.Fatal(err)
	}

	env := func(k string) string { return map[string]string{"TASKTO_DATA_DIR": dir}[k] }
	var stdout, stderr bytes.Buffer
	if err := runBackup(context.Background(), []string{"-"}, env, &stdout, &stderr); err != nil {
		t.Fatalf("taskto backup: %v\n%s", err, &stderr)
	}
	const damaged = "workspaces/1/spaces/1/.git"
	if !strings.Contains(stderr.String(), "warning: the repository "+damaged+" is damaged") {
		t.Fatalf("taskto backup said %q, want the damaged repository named", &stderr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, backup.StatusDir, backup.WarningsName))
	if err != nil {
		t.Fatal(err)
	}
	var w backup.Warnings
	if err := json.Unmarshal(raw, &w); err != nil || !slices.Equal(w.Damaged, []string{damaged}) || w.Created.IsZero() {
		t.Fatalf("warnings = %+v, %v", w, err)
	}
}

func TestBackupFailsWhenItCannotRecordItsWarningsInTheStatus(t *testing.T) {
	dir := t.TempDir()
	sp := access.Space{ID: 1, WorkspaceID: 1, Kind: access.Shared, Access: access.Write}
	author := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	if _, err := knowledge.New(dir, knowledge.Options{}).Put(context.Background(), sp, "notes.md", []byte("one"), "", author, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, backup.StatusDir), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"TASKTO_DATA_DIR": dir}[k] }
	var stdout, stderr bytes.Buffer
	err := runBackup(context.Background(), []string{"-"}, env, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "backup status") {
		t.Fatalf("taskto backup = %v, want it to fail saying the warnings weren't recorded", err)
	}
	if !strings.Contains(stderr.String(), "databases") {
		t.Fatalf("taskto backup said %q, want its summary before the failure", &stderr)
	}
}
