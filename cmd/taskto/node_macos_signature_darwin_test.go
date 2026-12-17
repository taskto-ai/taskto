//go:build arm64

package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNodeDarwinBuildProducesAProgramWhoseSignatureHasTheRuntimeFlag(t *testing.T) {
	needTools(t, "bash", "go", "codesign")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	out := filepath.Join(t.TempDir(), "taskto")
	cmd := exec.Command("bash", filepath.Join(root, ".github", "scripts", "node-darwin-build.sh"), "v9.9.9", out)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	details, err := exec.Command("codesign", "-d", "--verbose=4", out).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, details)
	}
	if !regexp.MustCompile(`flags=0x[0-9a-f]+\([^)]*runtime`).Match(details) || !strings.Contains(string(details), "Identifier=ai.taskto.node") {
		t.Errorf("the signature has no runtime flag or the wrong identifier:\n%s", details)
	}
	version, err := exec.Command(out, "--version").Output()
	if err != nil || strings.TrimSpace(string(version)) != "v9.9.9" {
		t.Errorf("the program says %q: %v", version, err)
	}
}
