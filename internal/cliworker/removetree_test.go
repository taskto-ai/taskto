//go:build unix

package cliworker

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveTreeStaysInsideTheTreeWhateverTheNames(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "inner", "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(base, "tree")
	for _, dir := range []string{"sub/deeper", "locked", "-rf", "...", "a b\nc", "dir with ../ in name"} {
		if err := os.MkdirAll(filepath.Join(tree, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, target := range map[string]string{
		"sub/up":        "../../outside",
		"sub/deeper/to": outside,
		"sub/file-link": keep,
		"dotdot":        "..",
		"slash":         "/",
		"-rf/up":        "../../outside/inner",
	} {
		if err := os.Symlink(target, filepath.Join(tree, path)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, "locked", "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(tree, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(tree, "sub"), 0o500); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(tree, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tree); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the tree stayed: %v", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "keep" {
		t.Fatalf("a file outside the tree: %q, %v", b, err)
	}
	for _, dir := range []string{outside, filepath.Join(outside, "inner")} {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v, %v", dir, info, err)
		}
	}
}

func TestRemoveTreeRemovesALinkWithoutFollowingIt(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(link, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "file")); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(filepath.Join(base, "missing"), false); err != nil {
		t.Fatal(err)
	}
}
