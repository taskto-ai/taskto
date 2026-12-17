package nodes

import (
	"bytes"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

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
