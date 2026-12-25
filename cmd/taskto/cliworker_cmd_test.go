//go:build unix

package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckWorkerImage(t *testing.T) {
	root := t.TempDir()
	homes := filepath.Join(root, "homes")
	for _, f := range []string{filepath.Join(root, "usr", "bin", "su"), filepath.Join(homes, "u1", "mine")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkWorkerImage(root, homes, false); err != nil {
		t.Fatalf("no setuid programs: %v", err)
	}
	if err := os.Chmod(filepath.Join(homes, "u1", "mine"), 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	if err := checkWorkerImage(root, homes, false); err != nil {
		t.Fatalf("a setuid file in a home: %v", err)
	}
	su := filepath.Join(root, "usr", "bin", "su")
	if err := os.Chmod(su, 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(su); err != nil || info.Mode()&os.ModeSetuid == 0 {
		t.Skip("this file system doesn't keep the setuid bit")
	}
	err := checkWorkerImage(root, homes, false)
	if err == nil || !strings.Contains(err.Error(), su) {
		t.Fatalf("a setuid su: %v", err)
	}
	if err := checkWorkerImage(root, homes, true); err != nil {
		t.Fatalf("with the override: %v", err)
	}
}

func TestCheckWorkerImageWarnsOfAFileItCannotStatAndStillRefusesASetuidProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a directory that can be listed and not searched")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "tmp", "listed")
	file := filepath.Join(dir, "file")
	su := filepath.Join(root, "usr", "su")
	for _, f := range []string{file, su} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	if err := checkWorkerImage(root, filepath.Join(root, "homes"), false); err != nil {
		t.Fatalf("a file that can't be checked stopped the worker: %v", err)
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), file) {
		t.Errorf("the log %q does not warn of %s", log.String(), file)
	}
	if err := os.Chmod(su, 0o700|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(su); err != nil || info.Mode()&os.ModeSetuid == 0 {
		t.Skip("this file system doesn't keep the setuid bit")
	}
	if err := checkWorkerImage(root, filepath.Join(root, "homes"), false); err == nil || !strings.Contains(err.Error(), su) {
		t.Fatalf("a setuid su beside a file that can't be checked: %v", err)
	}
}

func TestCLIWorkerRefusesToStartOnAnImageWithASetgidProgram(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "usr", "local", "bin", "opencode")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o755|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode()&os.ModeSetgid == 0 {
		t.Skip("this file system doesn't keep the setgid bit")
	}
	previous := workerImageRoot
	workerImageRoot = root
	t.Cleanup(func() { workerImageRoot = previous })
	err := runCLIWorker([]string{"-socket-owner", "not-an-owner", "-homes", filepath.Join(root, "homes")}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), bin) {
		t.Fatalf("a setgid opencode in the image: %v", err)
	}
}

func TestTheCLIWorkerRefusesAControlSocketInTheHomeConnectionsPlaceBeforeAnythingElse(t *testing.T) {
	old := workerImageRoot
	workerImageRoot = filepath.Join(shortDir(t), "no-such-root")
	t.Cleanup(func() { workerImageRoot = old })
	dir := shortDir(t)
	real := filepath.Join(dir, "proxy")
	madeDir(t, real)
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(real, "child")
	madeDir(t, deep)
	deepAlias := filepath.Join(dir, "deep-alias")
	if err := os.Symlink(deep, deepAlias); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for name, control := range map[string]string{
		"the same directory":                filepath.Join(real, "home.sock"),
		"through a link to it":              filepath.Join(alias, "home.sock"),
		"spelled with a dot dot":            filepath.Join(real, "..", "proxy", "home.sock"),
		"relative to the working directory": "proxy/home.sock",
		"a link followed by a dot dot":      deepAlias + "/../home.sock",
	} {
		err := runCLIWorker([]string{"-socket", control, "-proxy-socket", filepath.Join(real, "proxy.sock")}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "home connection's socket") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheWorkersApiSocketIsOwnerOnlySoItsLoadRouteNeedsTheServersIdentity(t *testing.T) {
	path := filepath.Join(shortDir(t), "run", "w.sock")
	ln, err := listenOwnerOnly(path, os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o600 {
		t.Fatalf("the worker's socket is %v", info.Mode())
	}
}
