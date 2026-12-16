//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func requireCLITurns(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("CLI turns on macOS need the macOS CLI process side, which is a separate change")
	}
}

func (a *activation) through(method, path, body string) (int, string) {
	a.t.Helper()
	client := a.s.Client(a.node.UserID, a.node.NodeID)
	if client == nil {
		a.t.Fatal("the computer is not connected")
	}
	ctx, cancel := context.WithTimeout(a.t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, strings.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	resp, err := client.RoundTrip(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String()
}

func eventuallyWithin(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (a *activation) turnOver(id string) (running, over bool) {
	list, err := a.worker.NodeTurnList(a.account)
	if err != nil {
		return false, false
	}
	for _, turn := range list {
		if turn.ID == id {
			return !turn.Over, turn.Over
		}
	}
	return false, false
}

func TestAUserModeNodePairsThroughTheServersRoutesAndConnectsWithoutRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("this test must run as an ordinary account")
	}
	a := newActivationWith(t, clitest.Scenario{}, activationOptions{user: true})
	a.connect()
	status, body := a.through(http.MethodGet, "/health", "")
	var health cliworker.NodeHealth
	if status != http.StatusOK || json.Unmarshal([]byte(body), &health) != nil || health.Protocol != pairProtocol {
		t.Fatalf("health through the tunnel: %d %s", status, body)
	}
	if listed := a.listed(1, a.node.NodeID); listed.Install != InstallUser || !listed.Confirmed || !listed.Online {
		t.Fatalf("the computer as the server lists it: %+v", listed)
	}
	rows, err := audit.List(t.Context(), a.s.db, audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	paired := 0
	for _, row := range rows {
		if row.Action == audit.NodePaired {
			paired++
			if row.Details["install"] != InstallUser {
				t.Errorf("node_paired details: %v", row.Details)
			}
		}
	}
	if paired != 1 {
		t.Fatalf("%d node_paired events", paired)
	}
	credential := filepath.Join(a.state, gateCredentialName)
	info, err := os.Lstat(credential)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatalf("the credential file: %v %v", info, err)
	}
	if info, err := os.Lstat(a.state); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory: %v %v", info, err)
	}
	eventually(t, "the status file to say connected", func() bool {
		data, err := os.ReadFile(filepath.Join(a.state, gateStatusName))
		if err != nil {
			return false
		}
		status, err := parseGateStatus(data)
		return err == nil && status.Tunnel == TunnelConnected
	})
	if _, got := readUserRecord(mustOpen(t, a.state), uint32(int64(os.Getuid())&math.MaxUint32)); got != recordPaired {
		t.Fatalf("the record is %v", got)
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

func TestAUserModeNodeAnswersTheBrowserRoutesOverTheTunnel(t *testing.T) {
	b := &countedBrowsers{personal: true, testing: true}
	probe := &factoryProbe{}
	a := newActivationWith(t, clitest.Scenario{}, activationOptions{user: true, browsers: probe.factory(b)})
	a.connect()
	path := fmt.Sprintf("/browser/users/%d", a.node.UserID)
	status, body := a.through(http.MethodGet, path, "")
	if status != http.StatusOK || !strings.Contains(body, `"personal"`) {
		t.Fatalf("browser status through the tunnel: %d %s", status, body)
	}
	if probe.built.Load() != 1 || probe.got.Host == nil || !probe.got.Host.Filtered {
		t.Fatalf("the browser host was not built behind the filter: %+v", probe.got)
	}
	if status, _ := a.through(http.MethodGet, "/browser/users/999", ""); status != http.StatusNotFound {
		t.Fatalf("another person's browser: %d", status)
	}
}

func TestAUserModeTurnRunsTheFakeCLIAsThePersonWithTheToolRelayAndKeepsTheCredentialOutOfIt(t *testing.T) {
	requireCLITurns(t)
	a := newActivationWith(t, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}}}, activationOptions{user: true})
	a.connect()
	conv := a.conversation()
	res := awaitTurn(t, a.startTurn(t.Context(), conv, "t1", "hello"))
	done := res.events[len(res.events)-1]
	if res.code != http.StatusOK || done.Type != cliworker.EventDone || done.Status != cliworker.StatusOK {
		t.Fatalf("the turn: %d %s", res.code, res.body)
	}
	want := `mcp list_spaces: ok {"spaces":[{"id":1,"name":"Private","kind":"private","access":"write","archived":false}]}`
	if !strings.Contains(done.Text, want) {
		t.Fatalf("the tool call did not reach the server through the in-process link: %q", done.Text)
	}
	d, err := a.worker.AccountDirs(a.account, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	calls := clitest.Calls(t, d.Config(cliworker.Claude))
	if len(calls) != 1 {
		t.Fatalf("the fake CLI ran %d times", len(calls))
	}
	if calls[0].UID != os.Getuid() || calls[0].UID == 0 {
		t.Errorf("the CLI ran as uid %d, not the person's %d", calls[0].UID, os.Getuid())
	}
	stored, err := os.ReadFile(filepath.Join(a.state, gateCredentialName))
	if err != nil {
		t.Fatal(err)
	}
	record, err := parseGateRecord(stored)
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range calls[0].Env {
		if strings.Contains(env, record.credential) {
			t.Errorf("the node's credential is in the CLI's environment")
		}
	}
	for _, arg := range calls[0].Args {
		if strings.Contains(arg, record.credential) {
			t.Errorf("the node's credential is in the CLI's command line")
		}
	}
	for _, dir := range []string{a.workdir, filepath.Dir(filepath.Dir(d.Config(cliworker.Claude)))} {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			body, err := fs.ReadFile(root.FS(), path)
			if err == nil && bytes.Contains(body, []byte(record.credential)) {
				t.Errorf("the node's credential is kept in %s", filepath.Join(dir, path))
			}
			return err
		})
		_ = root.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAUserModeToolCallThatChangesSomethingIsRefusedWithoutTheOwnersApproval(t *testing.T) {
	requireCLITurns(t)
	a := newActivationWith(t, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "write_doc", Args: map[string]any{"space": 1, "path": "note.md", "content": "hello"}}}}, activationOptions{user: true})
	a.connect()
	conv := a.conversation()
	res := awaitTurn(t, a.startTurn(t.Context(), conv, "t1", "write a note"))
	done := res.events[len(res.events)-1]
	if done.Type != cliworker.EventDone || strings.Contains(done.Text, "mcp write_doc: ok") || !strings.Contains(done.Text, "mcp write_doc:") {
		t.Fatalf("the change was not refused: %q", done.Text)
	}
	if n := a.toolCalls.Load(); n != 1 {
		t.Fatalf("the server saw %d tool calls", n)
	}
}

func TestARevokeEndsAUserModeTurnAtOnce(t *testing.T) {
	requireCLITurns(t)
	a := newActivationWith(t, clitest.Scenario{SleepMS: 120000}, activationOptions{user: true})
	a.connect()
	conv := a.conversation()
	ctx, cancel := context.WithCancel(t.Context())
	turn := a.startTurn(ctx, conv, "t1", "think for a long time")
	defer func() {
		cancel()
		awaitTurn(t, turn)
	}()
	id := fmt.Sprintf("c%d-t1", conv)
	eventually(t, "the turn to run on the computer", func() bool { running, _ := a.turnOver(id); return running })
	if err := a.s.Revoke(t.Context(), a.node.UserID, a.node.NodeID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the revoked computer's turn to end long before the grace", func() bool { _, over := a.turnOver(id); return over })
	if _, got := readUser(t, stateOf(a)); got != recordPaired {
		t.Fatalf("a revoked node keeps its record until the person removes it: %v", got)
	}
}

func stateOf(a *activation) *NodeState { return a.host.state }

func dropTunnel(a *activation) {
	closeAll(a.s.reg.loseWhere(func(e *Reservation) bool { return e.node == a.node.NodeID }))
}

func TestARevokeWhileAUserModeComputerIsOfflineLetsTheTurnRunUntilItsGraceEndsIt(t *testing.T) {
	requireCLITurns(t)
	var blocked atomic.Bool
	a := newActivationWith(t, clitest.Scenario{SleepMS: 120000}, activationOptions{user: true, grace: 1500 * time.Millisecond, blocked: &blocked})
	a.connect()
	conv := a.conversation()
	ctx, cancel := context.WithCancel(t.Context())
	turn := a.startTurn(ctx, conv, "t1", "think for a long time")
	defer func() {
		cancel()
		awaitTurn(t, turn)
	}()
	id := fmt.Sprintf("c%d-t1", conv)
	eventually(t, "the turn to run on the computer", func() bool { running, _ := a.turnOver(id); return running })
	blocked.Store(true)
	dropTunnel(a)
	if err := a.s.revokeRow(t.Context(), a.node.UserID, a.node.NodeID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if running, _ := a.turnOver(id); !running {
		t.Fatal("the turn ended before the grace although the computer could not hear the removal")
	}
	eventuallyWithin(t, 8*time.Second, "the grace to end the turn", func() bool { _, over := a.turnOver(id); return over })
}

func TestARevokeWhileAUserModeComputerIsOfflineEndsTheTurnAtOnceWhenTheComputerIsBackAndRefused(t *testing.T) {
	requireCLITurns(t)
	var blocked atomic.Bool
	a := newActivationWith(t, clitest.Scenario{SleepMS: 120000}, activationOptions{user: true, blocked: &blocked})
	a.connect()
	conv := a.conversation()
	ctx, cancel := context.WithCancel(t.Context())
	turn := a.startTurn(ctx, conv, "t1", "think for a long time")
	defer func() {
		cancel()
		awaitTurn(t, turn)
	}()
	id := fmt.Sprintf("c%d-t1", conv)
	eventually(t, "the turn to run on the computer", func() bool { running, _ := a.turnOver(id); return running })
	blocked.Store(true)
	dropTunnel(a)
	if err := a.s.revokeRow(t.Context(), a.node.UserID, a.node.NodeID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if running, _ := a.turnOver(id); !running {
		t.Fatal("the turn ended while the computer could not hear the removal")
	}
	blocked.Store(false)
	eventuallyWithin(t, 15*time.Second, "the refusal to end the turn", func() bool { _, over := a.turnOver(id); return over })
	eventually(t, "the status file to say the computer was removed", func() bool {
		data, err := os.ReadFile(filepath.Join(a.state, gateStatusName))
		if err != nil {
			return false
		}
		status, err := parseGateStatus(data)
		return err == nil && status.Tunnel == TunnelRevoked
	})
}

func TestASecondServeLeavesARunningUserModeTurnAlone(t *testing.T) {
	requireCLITurns(t)
	a := newActivationWith(t, clitest.Scenario{SleepMS: 120000}, activationOptions{user: true})
	a.connect()
	conv := a.conversation()
	ctx, cancel := context.WithCancel(t.Context())
	turn := a.startTurn(ctx, conv, "t1", "think for a long time")
	defer func() {
		cancel()
		awaitTurn(t, turn)
	}()
	id := fmt.Sprintf("c%d-t1", conv)
	eventually(t, "the turn to run on the computer", func() bool { running, _ := a.turnOver(id); return running })
	config := NodeCLIConfig{State: a.state, WorkDir: a.workdir, Dirs: a.dirs}
	second, _ := testUserHost(t, a.host.state, a.home)
	err := serveUserMode(t.Context(), NodeOptions{Sweep: config.Sweep, CLI: NewNodeCLIFactory(config)}, second)
	if err == nil || err.Error() != errServeRunning.Error() {
		t.Fatalf("the second serve: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if running, _ := a.turnOver(id); !running {
		t.Fatal("the second serve's start sweep ended the first one's turn")
	}
}
