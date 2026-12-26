package nodejobs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyAJobWhoseSupervisorHoldsItsLockIsLive(t *testing.T) {
	root := t.TempDir()
	if n, err := Live(filepath.Join(root, "none")); n != 0 || err != nil {
		t.Fatalf("a computer with no jobs: %d %v", n, err)
	}
	job := func(digit string, status Status, ended int64) string {
		dir := filepath.Join(root, "j"+strings.Repeat(digit, 32))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeState(dir, State{Status: status, PID: 1, Started: 1, Ended: ended}); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	job("a", Exited, 2)
	job("b", Running, 0)
	if n, err := Live(root); n != 0 || err != nil {
		t.Fatalf("an ended job and a lost one: %d %v", n, err)
	}
	release, err := holdLock(filepath.Join(job("c", Running, 0), lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if n, err := Live(root); n != 1 || err != nil {
		t.Fatalf("a held job: %d %v", n, err)
	}
}
