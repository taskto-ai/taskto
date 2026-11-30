package pinned

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAFailureCarriesNoStderrOfARunOnAPersonsText(t *testing.T) {
	_, err := Run(context.Background(), Command{Argv: []string{"/bin/sh", "-c", "echo private >&2; exit 3", "sh", "a private sentence"}, Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || strings.Contains(err.Error(), "private") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheRuntimeNeverStartsAsRoot(t *testing.T) {
	euid = func() int { return 0 }
	t.Cleanup(func() { euid = os.Geteuid })
	ran := filepath.Join(t.TempDir(), "ran")
	_, err := Run(context.Background(), Command{Argv: []string{"/bin/sh", "-c", "touch \"$0\"", ran}, Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatalf("the runtime started as root: %v", err)
	}
}
