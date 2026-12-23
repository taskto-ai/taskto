package shellterm_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNoProgramLinksTheShellEngine(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	for _, system := range []string{"linux", "darwin", "windows"} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "taskto.ai/taskto/cmd/...")
		cmd.Env = append(os.Environ(), "GOOS="+system, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", system, err)
		}
		linked := strings.Fields(string(out))
		if len(linked) == 0 {
			t.Fatalf("go list for %s named nothing", system)
		}
		for _, path := range linked {
			if path == "taskto.ai/taskto/internal/shellterm" {
				t.Errorf("a program for %s links the shell engine, which nothing may reach before its routes exist", system)
			}
		}
	}
}
