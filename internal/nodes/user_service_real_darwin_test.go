package nodes

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
)

var launchdPID = regexp.MustCompile(`(?m)^\s*pid = (\d+)\s*$`)

func launchdProcess(tool userTool, target string) int {
	out, err := tool("launchctl", "print", target)
	if m := launchdPID.FindStringSubmatch(out); err == nil && m != nil {
		pid, _ := strconv.Atoi(m[1])
		return pid
	}
	return 0
}

func TestARealLaunchAgentIsLoadedStartedRestartedByKeepAliveAndBootedOut(t *testing.T) {
	if os.Getenv("TASKTO_USER_SERVICE_IT") == "" {
		t.Skip("set TASKTO_USER_SERVICE_IT=1 to load a real LaunchAgent into this account's session")
	}
	if os.Geteuid() == 0 {
		t.Fatal("this test must run as an ordinary account")
	}
	if _, err := browser.AquaSession(); err != nil {
		t.Fatalf("there is no Aqua session for this account, which a LaunchAgent needs: %v", err)
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	stub := "#!/bin/sh\necho $$ > '" + pidFile + "'\nexec /bin/sleep 3600\n"
	stubPath := filepath.Join(t.TempDir(), "taskto")
	if err := os.WriteFile(stubPath, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	_, tempHome := newUserHome(t)
	var out bytes.Buffer
	host, err := productionUserServiceHost(&out)
	if err != nil {
		t.Fatal(err)
	}
	if host.home != tempHome {
		t.Fatalf("the test would use %s, not its own home", host.home)
	}
	backend := host.backend.(launchdBackend)
	backend.label = "ai.taskto.nodetest" + strconv.Itoa(os.Getpid())
	backend.plist = filepath.Join(tempHome, "Library", "LaunchAgents", backend.unitName())
	host.backend = backend
	host.terminal = func() bool { return true }
	host.privileges = func() error { return nil }
	host.program = func() (*os.File, error) { return os.Open(stubPath) }
	tool := runUserTool(userToolEnv(os.Getuid(), os.Getenv))
	if backend.inspect().loaded {
		t.Fatal("the test's own label is already loaded")
	}
	t.Cleanup(func() {
		_ = uninstallUserOn(host, true)
		if host.backend.inspect().loaded || pathExists(host.programPath()) {
			t.Errorf("the agent or the program is still there after the uninstall")
		}
	})
	if err := installUserOn(host, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	pidOf := func() int {
		data, err := os.ReadFile(pidFile)
		pid, convErr := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || convErr != nil {
			return 0
		}
		return pid
	}
	eventuallyWithin(t, 30*time.Second, "the agent to start", func() bool { return pidOf() > 1 && launchdProcess(tool, backend.target()) == pidOf() })
	if facts := host.backend.inspect(); !facts.loaded || !facts.active || facts.disabled {
		t.Fatalf("the agent: %+v", facts)
	}
	first := pidOf()
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 60*time.Second, "KeepAlive to start it again", func() bool { p := pidOf(); return p > 1 && p != first && launchdProcess(tool, backend.target()) == p })
	if err := installUserOn(host, false); err != nil {
		t.Fatalf("install again: %v", err)
	}
	if err := uninstallUserOn(host, true); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if host.backend.inspect().loaded || host.unitPresent() {
		t.Fatal("the agent is still loaded")
	}
}
