//go:build unix

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pinnedArchive(t *testing.T, dir, member, content string) map[string]any {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: member, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, member+".tar.gz")
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	return map[string]any{"url": "file://" + file, "sha256": hex.EncodeToString(sum[:]), "member": member}
}

func TestCLIWorkerInstallsACLIsHelperBesideIt(t *testing.T) {
	needTools(t, "sh", "curl", "jq", "sha256sum", "tar", "install")
	for _, arch := range []string{"amd64", "arm64"} {
		for _, tampered := range []bool{false, true} {
			files, out := t.TempDir(), filepath.Join(t.TempDir(), "bin")
			helper := pinnedArchive(t, files, "helper-"+arch, "the helper")
			if tampered {
				helper["sha256"] = strings.Repeat("0", 64)
			}
			cli := pinnedArchive(t, files, "cli-"+arch, "the cli")
			cli["helpers"] = map[string]any{"code-host": helper}
			b, err := json.Marshal(map[string]any{"clis": map[string]any{
				"codex": map[string]any{"version": "1.2.3", "platforms": map[string]any{arch: cli}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(files, "manifest.json")
			if err := os.WriteFile(manifest, b, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", filepath.Join("..", "..", "deploy", "cli-workers.sh"), "install", arch, out)
			cmd.Env = append(os.Environ(), "CLI_WORKERS_MANIFEST="+manifest)
			log, err := cmd.CombinedOutput()
			if tampered {
				if err == nil || !strings.Contains(string(log), "code-host: the download's sha256 isn't the manifest's") {
					t.Errorf("%s: a helper with another sha256: %v\n%s", arch, err, log)
				}
				if _, err := os.Stat(filepath.Join(out, "code-host")); !os.IsNotExist(err) {
					t.Errorf("%s: the refused helper was installed: %v", arch, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v\n%s", arch, err, log)
			}
			for name, want := range map[string]string{"codex": "the cli", "code-host": "the helper"} {
				path := filepath.Join(out, name)
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Errorf("%s: %s has %q: %v", arch, name, got, err)
					continue
				}
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != 0o755 {
					t.Errorf("%s: %s: mode %v: %v", arch, name, info.Mode(), err)
				}
			}
		}
	}
}
