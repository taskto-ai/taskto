//go:build linux || darwin

package cliworker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
)

func TestTheLiveTurnsAndSignInsAreReadFromTheRecordsTheWorkerKeeps(t *testing.T) {
	state := t.TempDir()
	if live, err := LiveOnNode(state); len(live) != 0 || err != nil {
		t.Fatalf("a computer that never ran a CLI: %v %v", live, err)
	}
	w := &Worker{cfg: Config{Layout: Layout{Root: filepath.Join(state, "cli")}}, node: &nodeState{}}
	if err := os.MkdirAll(w.stateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	ended := false
	end := func() {
		if !ended {
			ended = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	defer end()
	start, err := startTime(pid)
	if err != nil {
		t.Fatal(err)
	}
	boot := bootID()
	for path, line := range map[string]string{
		w.nodeRecord("turn", "one"):            fmt.Sprintf("%s %d %s\n", boot, pid, start),
		w.nodeRecord("login", "claude-main"):   fmt.Sprintf("%s %d %s\n", boot, pid, start),
		w.nodeRecord("turn", "reused"):         fmt.Sprintf("%s %d %s0\n", boot, pid, start),
		w.nodeRecord("turn", "beforeboot"):     fmt.Sprintf("another %d %s\n", pid, start),
		filepath.Join(w.stateDir(), "x-1.pid"): fmt.Sprintf("%s %d %s\n", boot, pid, start),
	} {
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	live, err := LiveOnNode(state)
	slices.SortFunc(live, func(a, b nodeactivity.Item) int { return len(b.Kind) - len(a.Kind) })
	if err != nil || !slices.Equal(live, []nodeactivity.Item{{Kind: nodeactivity.SignIn}, {Kind: nodeactivity.Turn}}) {
		t.Fatalf("%v %v", live, err)
	}
	end()
	if live, err := LiveOnNode(state); len(live) != 0 || err != nil {
		t.Fatalf("after the CLI ended: %v %v", live, err)
	}
}
