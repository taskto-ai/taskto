package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	macKillStateEnv = "TASKTO_MAC_KILL_HELPER_STATE"
	macKillChrome   = "TASKTO_MAC_KILL_HELPER_CHROME"
	macKillReady    = "browser-ready"
)

func TestMacNodeKillHelper(t *testing.T) {
	state := os.Getenv(macKillStateEnv)
	if state == "" {
		t.Skip("the node that the SIGKILL test kills")
	}
	h := &DesktopHost{State: state, Chrome: os.Getenv(macKillChrome), Filtered: true}
	m := NewManager(Config{Host: h, Filter: &FilterConfig{}, StartTimeout: 60 * time.Second})
	if err := m.Start(context.Background(), acct(1), Testing); err != nil {
		fmt.Println("start failed:", err)
		os.Exit(3)
	}
	fmt.Println(macKillReady)
	select {}
}

func startMacKillHelper(t *testing.T, state, chrome string) (*exec.Cmd, *bufio.Reader) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestMacNodeKillHelper$", "-test.v")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + state, macKillStateEnv + "=" + state, macKillChrome + "=" + chrome}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd, bufio.NewReader(out)
}

func waitMacReady(t *testing.T, out *bufio.Reader) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		for {
			line, err := out.ReadString('\n')
			if strings.Contains(line, macKillReady) {
				done <- nil
				return
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the node stopped before its browser was ready: %v", err)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("the browser was not ready in time")
	}
}

func killedNodesBrowser(t *testing.T) (state string, pgid int) {
	t.Helper()
	chrome := realMacChrome(t)
	state = shortState(t)
	cmd, out := startMacKillHelper(t, state, chrome)
	waitMacReady(t, out)
	raw, err := os.ReadFile(filepath.Join(state, "browser", "testing.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var rec procRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.PGID <= 1 {
		t.Fatalf("the record: %s %v", raw, err)
	}
	if groupStateOf(rec.PGID) != groupLive {
		t.Fatal("the recorded group is not running before the kill")
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, out)
	_ = cmd.Wait()
	return state, rec.PGID
}

func TestRealChromeEndsWhenTheMacNodeIsKilledWithSIGKILL(t *testing.T) {
	_, pgid := killedNodesBrowser(t)
	if !waitGroupEnded(pgid, 15*time.Second) {
		t.Fatal("Chrome's group outlived its killed node")
	}
}
