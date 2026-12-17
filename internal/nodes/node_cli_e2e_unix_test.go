//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestATurnRunsOnAPairedComputerAndItsCLIsToolCallReachesTheServerThroughTheRelay(t *testing.T) {
	a := newActivation(t, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}}})
	a.connect()
	conv := a.conversation()
	res := awaitTurn(t, a.startTurn(t.Context(), conv, "t1", "hello"))
	if res.code != http.StatusOK || len(res.events) == 0 {
		t.Fatalf("the turn: %d %s", res.code, res.body)
	}
	done := res.events[len(res.events)-1]
	if done.Type != cliworker.EventDone || done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	want := `mcp list_spaces: ok {"spaces":[{"id":1,"name":"Private","kind":"private","access":"write","archived":false}]}`
	if !strings.Contains(done.Text, want) {
		t.Fatalf("the tool call did not return the owner's private space: %q", done.Text)
	}
	var ran int
	if err := a.s.db.QueryRow(`SELECT count(*) FROM node_turns WHERE node_id = ? AND turn_id = ?`, a.node.NodeID, fmt.Sprintf("c%d-t1", conv)).Scan(&ran); err != nil || ran != 1 {
		t.Fatalf("the server's record of the turn: %d %v", ran, err)
	}
	d, err := a.worker.AccountDirs(a.account, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	calls := clitest.Calls(t, d.Config(cliworker.Claude))
	if len(calls) != 1 {
		t.Fatalf("the fake CLI ran %d times on the computer", len(calls))
	}
	if calls[0].UID != os.Getuid() {
		t.Errorf("the CLI ran as uid %d, not the node's own %d", calls[0].UID, os.Getuid())
	}
	if resolved, err := filepath.EvalSymlinks(a.workdir); err != nil || !strings.HasPrefix(calls[0].Dir, resolved+string(filepath.Separator)) {
		t.Errorf("the CLI ran in %q, outside the configured working folder %q", calls[0].Dir, a.workdir)
	}
	local := ""
	for _, env := range calls[0].Env {
		if v, ok := strings.CutPrefix(env, "TASKTO_TOOLS_TOKEN="); ok {
			local = v
		}
		if strings.Contains(env, "ttn1.") {
			t.Errorf("the server's token is in the CLI's environment")
		}
	}
	if local == "" {
		t.Fatal("the CLI was given no local token for the relay")
	}
	if n := a.toolCalls.Load(); n != 1 {
		t.Errorf("the server saw %d tool calls for one call of the CLI", n)
	}
	for _, dir := range []string{a.state, a.workdir, filepath.Dir(filepath.Dir(d.Config(cliworker.Claude)))} {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			body, err := fs.ReadFile(root.FS(), path)
			if err != nil {
				return err
			}
			if bytes.Contains(body, []byte("ttn1.")) {
				t.Errorf("the server's token is kept in %s on the computer", filepath.Join(dir, path))
			}
			return nil
		})
		_ = root.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestARevokeEndsARunningTurnOnTheComputerAtOnce(t *testing.T) {
	a := newActivation(t, clitest.Scenario{SleepMS: 120000})
	a.connect()
	conv := a.conversation()
	ctx, cancel := context.WithCancel(t.Context())
	turn := a.startTurn(ctx, conv, "t1", "think for a long time")
	defer func() {
		cancel()
		awaitTurn(t, turn)
	}()
	id := fmt.Sprintf("c%d-t1", conv)
	eventually(t, "the turn to run on the computer", func() bool {
		list, err := a.worker.NodeTurnList(a.account)
		if err != nil {
			return false
		}
		for _, turn := range list {
			if turn.ID == id && !turn.Over {
				return true
			}
		}
		return false
	})
	if err := a.s.Revoke(t.Context(), a.node.UserID, a.node.NodeID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the revoked computer's turn to end long before the grace", func() bool {
		list, err := a.worker.NodeTurnList(a.account)
		if err != nil {
			return false
		}
		for _, turn := range list {
			if turn.ID == id {
				return turn.Over
			}
		}
		return false
	})
	if _, err := a.worker.StartNode(cliworker.NodeTurnSpec{ID: "c1-t2", User: a.account.User, Identity: a.account.Identity, CLI: cliworker.Claude, Conversation: 1, Prompt: "again", Model: "default"}); err == nil {
		t.Error("a revoked computer started another turn")
	}
}
