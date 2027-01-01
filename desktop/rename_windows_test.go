package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestAFileThatIsReadIsReplacedOnceTheReaderLetsGo(t *testing.T) {
	target := filepath.Join(t.TempDir(), "journal.json")
	if err := replaceFile(target, []byte("old")); err != nil {
		t.Fatal(err)
	}
	temp := target + ".new"
	if err := os.WriteFile(temp, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var refused error
	err = renameOnceFree(temp, target, func(from, to string) error {
		err := os.Rename(from, to)
		if err != nil && refused == nil {
			refused = err
			if data, readErr := os.ReadFile(to); readErr != nil || string(data) != "old" {
				t.Errorf("the refused rename left %q, %v", data, readErr)
			}
			_ = reader.Close()
		}
		return err
	})
	if refused == nil {
		t.Fatal("the open file didn't stop the rename")
	}
	if data, readErr := os.ReadFile(target); err != nil || readErr != nil || string(data) != "new" {
		t.Fatalf("after %v: %v, %q, %v", refused, err, data, readErr)
	}
}

func TestARenameThatCantPassIsTriedOnce(t *testing.T) {
	dir := t.TempDir()
	tries := 0
	err := renameOnceFree(filepath.Join(dir, "missing"), filepath.Join(dir, "target"), func(from, to string) error {
		tries++
		return os.Rename(from, to)
	})
	if !errors.Is(err, fs.ErrNotExist) || tries != 1 {
		t.Fatalf("%v after %d tries", err, tries)
	}
}
