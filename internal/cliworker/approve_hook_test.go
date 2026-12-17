package cliworker

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApprovalHookReachesTheWorkerOverAUnixSocketInTheStateDirectory(t *testing.T) {
	dir, err := os.MkdirTemp("", "ap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	w := &Worker{cfg: Config{Layout: Layout{Root: dir}}, turns: map[string]*Turn{}, freed: make(chan struct{}), named: make(chan struct{})}
	if err := w.listenApprovals(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.closeApprovals(); w.wg.Wait() })
	if inState := len(filepath.Join(dir, ".approve.sock")) <= 100; inState != (w.approvalsDir == "") || inState && !strings.HasPrefix(w.approveSocket, dir) {
		t.Fatalf("the socket %q is not in the state directory %q", w.approveSocket, dir)
	}
	hook := `{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Write","tool_input":{"file_path":"a.txt"}}`
	var out, errOut bytes.Buffer
	code := runApprove(w.approveCommand(Claude)[2:], strings.NewReader(hook), &out, &errOut)
	if code != 2 || !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), "no running turn") {
		t.Fatalf("the worker's answer did not come back through the socket: %d %q %q", code, out.String(), errOut.String())
	}
	w.closeApprovals()
	if _, err := os.Lstat(w.approveSocket); err == nil {
		t.Fatal("the socket is left behind")
	}
}

func TestApprovalHookFailsClosedWhenTheWorkerIsNotThere(t *testing.T) {
	socket := filepath.Join(t.TempDir(), ".approve.sock")
	var out, errOut bytes.Buffer
	hook := `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"x"}}`
	code := runApprove([]string{socket, string(Claude)}, strings.NewReader(hook), &out, &errOut)
	if code != 2 || !strings.Contains(out.String(), `"behavior":"deny"`) {
		t.Fatalf("an unreachable worker did not deny: %d %q", code, out.String())
	}
}
