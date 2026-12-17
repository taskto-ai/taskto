//go:build linux || darwin

package nodes

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestTheSweepStopsAGroupAnEarlierRunRecordedAndNeedsNoServer(t *testing.T) {
	state := t.TempDir()
	cmd := exec.Command("/bin/sh", "-c", "exec sleep 60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-gone
	})
	records := filepath.Join(state, "cli", ".worker")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(records, "turn-old-1.pid")
	content := fmt.Sprintf("- %d %s\n", cmd.Process.Pid, recordedStartTime(t, cmd.Process.Pid))
	if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (NodeCLIConfig{State: state, Dirs: []string{t.TempDir()}}).Sweep(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the group an earlier run left is still running")
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the record is still there: %v", err)
	}
}
