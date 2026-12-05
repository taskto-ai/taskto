package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func processStartTime(t *testing.T, pid int) string {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	return fields[19]
}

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
		_ = unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
		<-gone
	})
	records := filepath.Join(state, "cli", ".worker")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(records, "turn-old-1.pid")
	content := fmt.Sprintf("- %d %s\n", cmd.Process.Pid, processStartTime(t, cmd.Process.Pid))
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

func TestTheNodeStopsWhatAnEarlierRunLeftBeforeTheGateSaysWhoItServes(t *testing.T) {
	if os.Getenv(handshakeFixtureEnv) != "" {
		runHandshakeFixture()
	}
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	node := newHandshakeNode(t)
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestTheNodeStopsWhatAnEarlierRunLeftBeforeTheGateSaysWhoItServes$")
	cmd.Env = append(os.Environ(), handshakeFixtureEnv+"=no pin")
	cmd.ExtraFiles = []*os.File{os.NewFile(uintptr(node.peer), "gate socket")}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.ExtraFiles[0].Close()
	defer func() { _ = cmd.Wait() }()
	frame, err := gateIdentity{PID: testPID(cmd.Process.Pid), UID: uid, GID: gid}.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := node.writer.Write(frame); err != nil {
		t.Fatal(err)
	}
	_ = node.writer.Close()
	var swept atomic.Int32
	opts := NodeOptions{Sweep: func() error {
		swept.Add(1)
		return nil
	}}
	own := gateIdentity{PID: testPID(os.Getpid()), UID: uid + 1000, GID: gid + 1000}
	err = runNodeHandshakeWith(t.Context(), opts, node.socket, node.identity, own, time.Now().Add(5*time.Second))
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("read the paired account")) {
		t.Fatalf("got %v", err)
	}
	if swept.Load() != 1 {
		t.Fatalf("the sweep ran %d times before the gate named the account", swept.Load())
	}
}
