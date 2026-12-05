package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/serverkey"
)

type activation struct {
	*tunnelEnv
	t       *testing.T
	cli     *cliaccounts.Service
	account cliowner.Account
	ended   chan error
	gate    *gateRun

	workdir   string
	toolCalls atomic.Int32

	mu     sync.Mutex
	built  NodeCLIWorker
	worker *cliworker.Worker
	state  string
}

func (a *activation) capture(next NodeCLIFactory) NodeCLIFactory {
	return func(account cliowner.Account) (NodeCLIWorker, error) {
		w, err := next(account)
		a.mu.Lock()
		a.built = w
		a.mu.Unlock()
		return w, err
	}
}

func newActivation(t *testing.T, scenario clitest.Scenario) *activation {
	t.Helper()
	e := newTunnelEnv(t)
	a := &activation{tunnelEnv: e, t: t, account: cliowner.Account{User: e.node.UserID, Identity: e.node.Identity}, ended: make(chan error, 1)}
	db := e.s.db
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spaces := access.New(db, nil)
	tools := agenttools.New(agenttools.Options{
		DB: db, Key: key, Access: spaces, Boards: boards.New(db, spaces), Apps: apps.New(db, spaces),
		Knowledge: knowledge.New(filepath.Join(t.TempDir(), "data"), knowledge.Options{}),
	})
	server, err := cliworker.New(cliworker.Config{Layout: cliworker.Layout{Root: filepath.Join(t.TempDir(), "cli")}, Bins: map[cliworker.CLI]string{}, Path: "/usr/bin:/bin", StopGrace: time.Second, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	a.cli = cliaccounts.New(db, cliaccounts.LocalUnsafe, cliaccounts.LocalWorker(server))
	t.Cleanup(a.cli.Close)
	a.cli.SetNodeTools(key)
	a.cli.SetNodes(e.s)
	mcp := mcpserver.ForNodes("test", tools)
	e.s.SetTools(func(ctx context.Context, node int64, token string) (http.Handler, error) {
		admit, err := a.cli.NodeTools(ctx, node, token)
		if err != nil {
			return nil, err
		}
		bound := mcp.Bind(mcpserver.NodeAdmit(admit))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"tools/call"`)) {
				a.toolCalls.Add(1)
			}
			bound.ServeHTTP(w, r)
		}), nil
	})
	mustExec(t, db, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, node_id) VALUES (?, 'claude', 1, 'connected', 'claude.ai', ?)`, e.node.UserID, e.node.NodeID)

	bins := clitest.Install(t, t.TempDir())
	replaceLinksWithPrograms(t, bins)
	var dirs []string
	seen := map[string]bool{}
	for _, path := range bins {
		if d := filepath.Dir(path); !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	a.state = t.TempDir()
	a.workdir = filepath.Join(t.TempDir(), "work")
	factory := a.capture(NewNodeCLIFactory(NodeCLIConfig{State: a.state, WorkDir: a.workdir, Dirs: dirs}))
	a.gate = startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
	a.gate.tunnel.relay = productionGateRelay(always(e.gateRecord()))
	go func() {
		pinned, err := readPinFrame(a.gate.node, pinCompleteWithin)
		if err != nil {
			_ = a.gate.node.Close()
			a.ended <- err
			return
		}
		a.ended <- NodeOptions{Account: pinned, CLI: factory}.serve(t.Context(), a.gate.node)
	}()
	a.gate.start()
	eventually(t, "the node's worker to be built", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.built.Handler != nil
	})
	a.worker = a.builtWorker()
	d, err := a.worker.AccountDirs(a.account, cliworker.Claude, "")
	if err != nil {
		t.Fatal(err)
	}
	clitest.SignIn(t, "claude", d.Config(cliworker.Claude))
	clitest.WriteScenario(t, d.Config(cliworker.Claude), scenario)
	return a
}

func (a *activation) builtWorker() *cliworker.Worker {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.built.worker
}

func (a *activation) connect() {
	a.t.Helper()
	eventually(a.t, "the computer's tunnel", func() bool { return a.s.Online(a.node.NodeID) })
}

func (a *activation) conversation() int64 {
	a.t.Helper()
	var id int64
	if err := a.s.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (1, ?, 1) RETURNING id`, a.node.UserID).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return id
}

func (a *activation) authorize(r *http.Request) (conversations.Principal, error) {
	var id int64
	if _, err := fmt.Sscanf(r.Header.Get("Authorization"), "Bearer conv-%d", &id); err != nil {
		return conversations.Principal{}, err
	}
	return conversations.PrincipalOf(r.Context(), a.s.db, id)
}

type turnResult struct {
	code   int
	events []cliworker.Event
	body   string
}

func (a *activation) startTurn(ctx context.Context, conversation int64, turn, prompt string) <-chan turnResult {
	a.t.Helper()
	out := make(chan turnResult, 1)
	body, err := json.Marshal(map[string]any{"turn": turn, "cli": "claude", "model": "default", "prompt": prompt, "model_revision": 7})
	if err != nil {
		a.t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/cli/turn", bytes.NewReader(body))
	r.Header.Set("Authorization", fmt.Sprintf("Bearer conv-%d", conversation))
	go func() {
		rec := httptest.NewRecorder()
		a.cli.TurnRoutes(a.authorize).ServeHTTP(rec, r)
		res := turnResult{code: rec.Code, body: rec.Body.String()}
		sc := bufio.NewScanner(strings.NewReader(res.body))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var ev cliworker.Event
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				res.events = append(res.events, ev)
			}
		}
		out <- res
	}()
	return out
}

func awaitTurn(t *testing.T, c <-chan turnResult) turnResult {
	t.Helper()
	select {
	case res := <-c:
		return res
	case <-time.After(60 * time.Second):
		t.Fatal("the turn did not end")
		return turnResult{}
	}
}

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
	if !strings.HasPrefix(calls[0].Dir, a.workdir+string(filepath.Separator)) {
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

func replaceLinksWithPrograms(t *testing.T, bins map[string]string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range bins {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(exe, path); err == nil {
			continue
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
