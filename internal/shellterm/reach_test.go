package shellterm_test

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const engine = "taskto.ai/taskto/internal/shellterm"

var mayOpenAShell = []string{
	"taskto.ai/taskto/cmd/taskto",
	"taskto.ai/taskto/internal/localterm",
	"taskto.ai/taskto/internal/nodes",
	"taskto.ai/taskto/internal/nodeterminals",
}

func goList(t *testing.T, system string, args ...string) []string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Env = append(os.Environ(), "GOOS="+system, "CGO_ENABLED=0")
	var complaints strings.Builder
	cmd.Stderr = &complaints
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list for %s: %v\n%s", system, err, complaints.String())
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		t.Fatalf("go list for %s named nothing", system)
	}
	return lines
}

func TestOnlyThePersonsTerminalsImportTheShellEngine(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"linux", "darwin", "windows"} {
		for _, line := range goList(t, system, "-f", `{{.ImportPath}} {{join .Imports " "}}`, "taskto.ai/taskto/...") {
			fields := strings.Fields(line)
			if slices.Contains(fields[1:], engine) && !slices.Contains(mayOpenAShell, fields[0]) {
				t.Errorf("%s imports the shell engine for %s: only a person's own terminal may open a shell, never an agent's tool", fields[0], system)
			}
		}
	}
}

func TestTheLoadToolLinksNoShellEngine(t *testing.T) {
	t.Parallel()
	if slices.Contains(goList(t, "linux", "-deps", "taskto.ai/taskto/cmd/taskto-load"), engine) {
		t.Error("the load tool links the shell engine")
	}
}
