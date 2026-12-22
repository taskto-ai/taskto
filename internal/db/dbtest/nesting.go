//go:build dbguard

package dbtest

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db"
)

const (
	nestEnv    = "TASKTO_TEST_NEST"
	nestedExit = 3
)

func EndsTheRun(t *testing.T, first, second string, nest func()) {
	t.Helper()
	if os.Getenv(nestEnv) == t.Name() {
		nest()
		t.Fatal("the run went on after a nested connection")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pattern := "^" + strings.ReplaceAll(t.Name(), "/", "$/^") + "$"
	cmd := exec.CommandContext(t.Context(), exe, "-test.run="+pattern)
	cmd.Env = append(os.Environ(), nestEnv+"="+t.Name())
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != nestedExit {
		t.Fatalf("%v, want exit %d\n%s", err, nestedExit, out)
	}
	held, taken, found := strings.Cut(string(out), "--- the second one here:")
	taken, _, _ = strings.Cut(taken, "dbtest.EndsTheRun")
	if !found || !strings.Contains(held, first) || !strings.Contains(taken, second) {
		t.Fatalf("the report names not both of %s and %s:\n%s", first, second, out)
	}
}

func HoldOne(t *testing.T) {
	t.Helper()
	sqlDB, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	tx, err := sqlDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
}
