//go:build linux || darwin

package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/browser"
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
	dirs    []string
	host    userHost
	reports *reports
	home    string
	cli     *cliaccounts.Service
	account cliowner.Account
	ended   chan error
	gate    *gateRun

	workdir      string
	terminalHome string
	toolCalls    atomic.Int32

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

type activationOptions struct {
	user      bool
	terminals bool
	models    bool
	grace     time.Duration
	blocked   *atomic.Bool
	browsers  NodeBrowserFactory
}

func newActivation(t *testing.T, scenario clitest.Scenario) *activation {
	t.Helper()
	return newActivationWith(t, scenario, activationOptions{})
}

func newActivationWith(t *testing.T, scenario clitest.Scenario, o activationOptions) *activation {
	t.Helper()
	env := envOptions{unpaired: o.user}
	if o.blocked != nil {
		env.wrap = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if o.blocked.Load() && strings.HasPrefix(r.URL.Path, "/node/") {
					http.Error(w, "down", http.StatusServiceUnavailable)
					return
				}
				next.ServeHTTP(w, r)
			})
		}
	}
	e := newTunnelEnv(t, env)
	a := &activation{tunnelEnv: e, t: t, ended: make(chan error, 1)}
	if !o.user {
		a.account = cliowner.Account{User: e.node.UserID, Identity: e.node.Identity}
	}
	a.wireServer()
	if !o.user {
		a.addCLIAccount()
	}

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
	a.dirs = dirs
	if o.user {
		a.state = a.openUserState()
	} else {
		a.state = t.TempDir()
	}
	a.workdir = filepath.Join(t.TempDir(), "work")
	config := NodeCLIConfig{State: a.state, WorkDir: a.workdir, Dirs: dirs, grace: o.grace}
	factory := a.capture(NewNodeCLIFactory(config))
	if o.user {
		opts := NodeOptions{CLI: factory, Sweep: config.Sweep, Browsers: o.browsers, Display: func() ([]string, error) { return nil, nil }}
		if o.terminals {
			a.terminalHome = realTempDir(t)
			opts.Terminals = testTerminals(t, a.host.state, a.terminalHome)
		}
		if o.models {
			opts.Models = NewNodeModelsFactory(a.host.state)
			opts.Hold = WorkSwitch(a.host.state)
		}
		a.startUser(opts)
	} else {
		a.gate = startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
		a.gate.tunnel.relay = productionGateRelay(always(e.gateRecord()))
		go func() {
			pinned, mark, err := readPinFrame(a.gate.node, pinCompleteWithin)
			if err != nil {
				_ = a.gate.node.Close()
				a.ended <- err
				return
			}
			a.ended <- NodeOptions{Account: pinned, pairing: mark, CLI: factory}.serve(t.Context(), a.gate.node)
		}()
		a.gate.start()
	}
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

func (a *activation) wireServer() {
	a.t.Helper()
	t, e := a.t, a.tunnelEnv
	db := e.s.db
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spaces := access.New(db, nil)
	policy := agentpolicy.New(db)
	tools := agenttools.New(agenttools.Options{
		DB: db, Key: key, Access: spaces, Policy: policy, Boards: boards.New(db, spaces), Apps: apps.New(db, spaces),
		Knowledge: knowledge.New(filepath.Join(t.TempDir(), "data"), knowledge.Options{}),
	})
	server, err := cliworker.New(cliworker.Config{Layout: cliworker.Layout{Root: filepath.Join(t.TempDir(), "cli")}, Bins: map[cliworker.CLI]string{}, Path: "/usr/bin:/bin", StopGrace: time.Second, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	a.cli = cliaccounts.New(db, cliaccounts.LocalUnsafe, cliaccounts.LocalWorker(server))
	t.Cleanup(a.cli.Close)
	a.cli.SetPolicy(policy)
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
}

func (a *activation) addCLIAccount() {
	a.t.Helper()
	mustExec(a.t, a.s.db, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, node_id) VALUES (?, 'claude', 1, 'connected', 'claude.ai', ?)`, a.node.UserID, a.node.NodeID)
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
	if err := a.s.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (1, ?, (SELECT coalesce(max(agent_id), 0) + 1 FROM conversations)) RETURNING id`, a.node.UserID).Scan(&id); err != nil {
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

type countedBrowsers struct {
	browser.Browsers
	calls    atomic.Int32
	personal bool
	testing  bool
}

func (c *countedBrowsers) Availability(context.Context) map[browser.Kind]bool {
	return map[browser.Kind]bool{browser.Personal: c.personal, browser.Testing: c.testing}
}

func (c *countedBrowsers) Status(context.Context, cliowner.Account) (map[browser.Kind]browser.State, error) {
	c.calls.Add(1)
	return map[browser.Kind]browser.State{
		browser.Personal: {Available: c.personal},
		browser.Testing:  {Available: c.testing},
	}, nil
}

type factoryProbe struct {
	built, stopped atomic.Int32
	got            NodeBrowserSpec
	stop           func()
}

func (p *factoryProbe) factory(b browser.Browsers) NodeBrowserFactory {
	return func(spec NodeBrowserSpec) (browser.Browsers, func(), error) {
		p.built.Add(1)
		p.got = spec
		stop := func() { p.stopped.Add(1) }
		if p.stop != nil {
			stop = p.stop
		}
		return b, stop, nil
	}
}
