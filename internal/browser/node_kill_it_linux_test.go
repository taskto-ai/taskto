//go:build linux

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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	killHelperEnv   = "TASKTO_KILL_HELPER_STATE"
	killHelperUID   = 1000
	killHelperReady = "browser-ready"
)

func TestNodeKillHelper(t *testing.T) {
	state := os.Getenv(killHelperEnv)
	if state == "" {
		t.Skip("the node that the SIGKILL test kills")
	}
	h := &DesktopHost{
		State:    state,
		Chrome:   os.Getenv("TASKTO_KILL_HELPER_CHROME"),
		Display:  func() ([]string, error) { return []string{"DISPLAY=" + os.Getenv("TASKTO_KILL_HELPER_DISPLAY")}, nil },
		Filtered: true,
	}
	m := NewManager(Config{Host: h, Filter: &FilterConfig{}, StartTimeout: 60 * time.Second})
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		fmt.Println("start failed:", err)
		os.Exit(3)
	}
	fmt.Println(killHelperReady)
	select {}
}

func within(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func liveGroupMembers(t *testing.T, pgid int) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var live []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		rest := string(raw[strings.LastIndexByte(string(raw), ')')+2:])
		fields := strings.Fields(rest)
		if len(fields) > 2 && fields[0] != "Z" && fields[2] == strconv.Itoa(pgid) {
			live = append(live, pid)
		}
	}
	return live
}

type killHelper struct {
	cmd    *exec.Cmd
	out    *bufio.Reader
	record string
}

func startKillHelper(t *testing.T, exe, state, chrome, display string) *killHelper {
	t.Helper()
	cmd := exec.Command(exe, "-test.run=^TestNodeKillHelper$", "-test.v")
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + state,
		killHelperEnv + "=" + state, "TASKTO_KILL_HELPER_CHROME=" + chrome, "TASKTO_KILL_HELPER_DISPLAY=" + display,
	}
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: killHelperUID, Gid: killHelperUID}}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return &killHelper{cmd: cmd, out: bufio.NewReader(out), record: filepath.Join(state, "browser", "personal.pid")}
}

func (h *killHelper) waitReady(t *testing.T) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		for {
			line, err := h.out.ReadString('\n')
			if strings.Contains(line, killHelperReady) {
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

func (h *killHelper) group(t *testing.T) int {
	t.Helper()
	var rec procRecord
	within(t, 60*time.Second, "the process record", func() bool {
		raw, err := os.ReadFile(h.record)
		return err == nil && json.Unmarshal(raw, &rec) == nil && rec.PGID > 1
	})
	return rec.PGID
}

func (h *killHelper) kill(t *testing.T) {
	t.Helper()
	if err := h.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, h.out)
	_ = h.cmd.Wait()
}

func killFixture(t *testing.T) (exe, state, chrome, display string) {
	t.Helper()
	chrome = realChromium(t)
	display = realXvfb(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp("/tmp", "k")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	state = filepath.Join(base, "s")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		if err := os.Chmod(base, 0o755); err != nil {
			t.Fatal(err)
		}
		copied := filepath.Join(base, "node.test")
		src, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(copied, src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(state, killHelperUID, killHelperUID); err != nil {
			t.Fatal(err)
		}
		exe = copied
	}
	return exe, state, chrome, display
}

func TestChromeEndsWhenTheNodeIsKilledWithSIGKILL(t *testing.T) {
	exe, state, chrome, display := killFixture(t)
	for round := 1; round <= 2; round++ {
		node := startKillHelper(t, exe, state, chrome, display)
		node.waitReady(t)
		pgid := node.group(t)
		if len(liveGroupMembers(t, pgid)) == 0 {
			t.Fatalf("round %d: the recorded group has no live member before the kill", round)
		}
		node.kill(t)
		within(t, 10*time.Second, fmt.Sprintf("round %d: Chrome's whole group to end", round), func() bool {
			return len(liveGroupMembers(t, pgid)) == 0
		})
	}
}

func TestChromeEndsWhenTheNodeIsKilledAsSoonAsItIsRecorded(t *testing.T) {
	exe, state, chrome, display := killFixture(t)
	node := startKillHelper(t, exe, state, chrome, display)
	pgid := node.group(t)
	node.kill(t)
	within(t, 10*time.Second, "Chrome's whole group to end", func() bool { return len(liveGroupMembers(t, pgid)) == 0 })
}

func TestChromeEndsWhenTheNodeIsKilledWhileChromeIsSuspended(t *testing.T) {
	for name, suspend := range map[string]func(members, helpers []int) []int{
		"one helper": func(_, helpers []int) []int { return helpers[:1] },
		"all of it":  func(members, _ []int) []int { return members },
	} {
		t.Run(name, func(t *testing.T) {
			exe, state, chrome, display := killFixture(t)
			node := startKillHelper(t, exe, state, chrome, display)
			node.waitReady(t)
			pgid := node.group(t)
			var chromes, helpers []int
			within(t, 30*time.Second, "a helper process of Chrome", func() bool {
				chromes, helpers = chromes[:0], helpers[:0]
				for _, pid := range liveGroupMembers(t, pgid) {
					raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
					if err != nil || strings.Contains(string(raw), "kill -9 0") {
						continue
					}
					chromes = append(chromes, pid)
					if strings.Contains(string(raw), "--type=") {
						helpers = append(helpers, pid)
					}
				}
				return len(helpers) > 0
			})
			for _, pid := range suspend(chromes, helpers) {
				if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
					t.Fatal(err)
				}
			}
			node.kill(t)
			within(t, 10*time.Second, "Chrome's whole group to end with Chrome suspended", func() bool {
				return len(liveGroupMembers(t, pgid)) == 0
			})
		})
	}
}
