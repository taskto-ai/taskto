package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeCommandsUnsupported(t *testing.T) {
	if os.Getenv("TASKTO_TEST_NODE_DISPATCH") == "1" {
		os.Args = append([]string{"taskto"}, os.Args[3:]...)
		main()
		return
	}
	protected := "taskto node: " + errProtectedNode.Error() + "\n"
	for _, args := range [][]string{{"node", "unknown", "private-input"}} {
		checkCommandRefusal(t, args, protected)
	}
	for args, usage := range map[string]string{
		"node gate":               "usage: taskto node gate (started by the protected install's service)",
		"node gate --person x":    "usage: taskto node gate (started by the protected install's service)",
		"node run":                "usage: taskto node run (started by the protected install's service)",
		"node run --pipe x":       "usage: taskto node run (started by the protected install's service)",
		"node":                    "usage: taskto node install | pair | pair-account | serve | unpair | uninstall | service | running | doctor | update | settings | folder | clis | terminal | pause | resume",
		"node update extra":       "usage: taskto node update [--check]",
		"node settings":           "usage: taskto node settings show [--json] | set <key> <value> | unset <key>; the keys are browser.chrome, browser.allow_lan, cli.tunnel_grace, cli.keep_awake, updates",
		"node serve extra":        "usage: taskto node serve [--with-app]",
		"node unpair extra":       "usage: taskto node unpair",
		"node install extra":      "usage: taskto node install [--user | --protected]",
		"node doctor extra":       "usage: taskto node doctor [--json]",
		"node uninstall --bogus":  "usage: taskto node uninstall [--forget]",
		"node uninstall one more": "usage: taskto node uninstall [--forget]",
	} {
		checkCommandRefusal(t, strings.Fields(args), "taskto node: "+usage+"\n")
	}
	for _, args := range [][]string{{"internal-node-installer"}, {"internal-node-setup"}, {"internal-gate-bootstrap"}} {
		checkCommandRefusal(t, args, "taskto "+args[0]+": this command is not used on this operating system\n")
	}
}

func TestWindowsBuildRefusesServerAndHelpers(t *testing.T) {
	for _, args := range [][]string{nil, {"cli-worker"}, {"backup"}, {"agent-compact"}} {
		checkCommandRefusal(t, args, "taskto: this build cannot run on Windows yet\n")
	}
}

type dispatched struct {
	code   int
	stdout string
}

func runDispatched(t *testing.T, stdin string, args ...string) dispatched {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, append([]string{"-test.run=^TestNodeCommandsUnsupported$", "--"}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "TASKTO_TEST_NODE_DISPATCH=1")
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return dispatched{0, out.String()}
	case errors.As(err, &exit):
		return dispatched{exit.ExitCode(), out.String()}
	}
	t.Fatal(err)
	return dispatched{}
}

func approvalWorker(t *testing.T, reply string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, ".approve.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			n, _ := conn.Read(buf)
			if bytes.Contains(buf[:n], []byte(`"cli":"claude"`)) {
				_, _ = conn.Write([]byte(reply + "\n"))
			}
			_ = conn.Close()
		}
	}()
	return socket
}

func TestWindowsDispatchesTheApprovalHookToTheWorkersUnixSocket(t *testing.T) {
	hook := `{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Write","tool_input":{"file_path":"a.txt"}}`
	allowed := runDispatched(t, hook, "cli-approve", approvalWorker(t, `{"allow":true}`), "claude")
	if allowed.code != 0 || !strings.Contains(allowed.stdout, `"permissionDecision":"allow"`) {
		t.Fatalf("an allowed question: %d %q", allowed.code, allowed.stdout)
	}
	denied := runDispatched(t, hook, "cli-approve", approvalWorker(t, `{"allow":false,"reason":"not here"}`), "claude")
	if denied.code != 2 || !strings.Contains(denied.stdout, `"permissionDecision":"deny"`) || !strings.Contains(denied.stdout, "not here") {
		t.Fatalf("a denied question: %d %q", denied.code, denied.stdout)
	}
	lost := runDispatched(t, hook, "cli-approve", filepath.Join(t.TempDir(), "none.sock"), "claude")
	if lost.code != 2 || !strings.Contains(lost.stdout, `"permissionDecision":"deny"`) {
		t.Fatalf("a worker that is not there must deny: %d %q", lost.code, lost.stdout)
	}
	if usage := runDispatched(t, hook, "cli-approve"); usage.code != 2 {
		t.Fatalf("an approval hook with no socket: %d %q", usage.code, usage.stdout)
	}
}

func TestWindowsDispatchesTheHelperAndTheKeeperAndRefusesWhatTheyCannotDo(t *testing.T) {
	if got := runDispatched(t, "", "cli-helper"); got.code != 2 {
		t.Fatalf("the CLI helper with no request: %d %q", got.code, got.stdout)
	}
	if got := runDispatched(t, "", "keep", "extra"); got.code != 2 {
		t.Fatalf("the keeper with an argument: %d", got.code)
	}
}
