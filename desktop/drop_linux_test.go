//go:build linux && gtk3

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func put(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func shape(t *testing.T, tree []*droppedEntry) string {
	t.Helper()
	text, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestADropListsOnlyWhatWasDropped(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "beside.txt", "one.txt", "work/a.md", "work/sub/b.txt")
	tree, files := listDropped([]string{filepath.Join(dir, "one.txt"), filepath.Join(dir, "work")})
	want := []string{filepath.Join(dir, "one.txt"), filepath.Join(dir, "work/a.md"), filepath.Join(dir, "work/sub/b.txt")}
	if !slices.Equal(files, want) {
		t.Errorf("%q", files)
	}
	if got := shape(t, tree); got != `[{"name":"one.txt","dir":false,"file":0,"items":null},{"name":"work","dir":true,"file":-1,"items":[{"name":"a.md","dir":false,"file":1,"items":null},{"name":"sub","dir":true,"file":-1,"items":[{"name":"b.txt","dir":false,"file":2,"items":null}]}]}]` {
		t.Error(got)
	}
}

func TestADroppedFolderNeverLeadsOutOfItself(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "secret.txt", "private/key", "work/ok.txt", "work/.git/config", "work/node_modules/x.js")
	for name, to := range map[string]string{"work/file-link": "secret.txt", "work/folder-link": "private"} {
		if err := os.Symlink(filepath.Join(dir, to), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "work/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	tree, files := listDropped([]string{filepath.Join(dir, "work")})
	if !slices.Equal(files, []string{filepath.Join(dir, "work/ok.txt")}) {
		t.Errorf("%q", files)
	}
	if len(tree[0].Items) != 6 {
		t.Errorf("what is left out is not named: %s", shape(t, tree))
	}
}

func TestADropThatIsTooLargeStopsJustPastTheLimit(t *testing.T) {
	dir := t.TempDir()
	for i := range maxDropped + 20 {
		put(t, dir, fmt.Sprintf("many/%04d", i))
	}
	put(t, dir, "after.txt")
	tree, files := listDropped([]string{filepath.Join(dir, "many"), filepath.Join(dir, "after.txt")})
	if len(tree) != 1 || len(files) != maxDropped-1 {
		t.Errorf("%d entries, %d files", len(tree), len(files))
	}
}

func TestADroppedFileThatCannotBeReadIsNamedAndNotGiven(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "bad\xff.txt")
	tree, files := listDropped([]string{filepath.Join(dir, "gone.txt"), filepath.Join(dir, "bad\xff.txt")})
	if len(files) != 0 || len(tree) != 2 || tree[0].Name != "gone.txt" || tree[1].Name != "bad\uFFFD.txt" {
		t.Errorf("%q %s", files, shape(t, tree))
	}
}
