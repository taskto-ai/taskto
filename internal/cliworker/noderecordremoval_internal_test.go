//go:build unix

package cliworker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestARecordIsRemovedOnlyFromTheStateFolderUnderARecordName(t *testing.T) {
	root := t.TempDir()
	w := &Worker{cfg: Config{Layout: Layout{Root: root}}}
	state := w.stateDir()
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	old := groupExistsNow
	groupExistsNow = func(int) bool { return false }
	t.Cleanup(func() { groupExistsNow = old })

	own := filepath.Join(state, "login-claude-main-1.pid")
	otherName := filepath.Join(state, "notes.pid")
	outside := filepath.Join(elsewhere, "login-claude-main-2.pid")
	nested := filepath.Join(state, "sub", "login-claude-main-3.pid")
	if err := os.MkdirAll(filepath.Dir(nested), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{own, otherName, outside, nested} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if gone, removed := w.removeRecord(own, 1); !gone || !removed {
		t.Fatal("a record in the state folder was not removed")
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatalf("the record is still there: %v", err)
	}
	for _, p := range []string{otherName, outside, nested} {
		if gone, removed := w.removeRecord(p, 1); gone || removed {
			t.Fatalf("%s was taken for a record", p)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s was removed: %v", p, err)
		}
	}
}
