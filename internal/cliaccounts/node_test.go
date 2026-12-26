//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
)

type seenRequest struct {
	method, path, query string
	header              http.Header
	body                []byte
}

type realNode struct {
	e         *turnEnv
	t         *testing.T
	w         *cliworker.Worker
	handler   http.Handler
	srv       *httptest.Server
	id        int64
	user      int64
	acct      cliowner.Account
	dirs      map[cliworker.CLI]cliworker.Dirs
	mu        sync.Mutex
	seen      []seenRequest
	missing   map[cliworker.CLI]bool
	badHealth bool
	enter     func(r *http.Request)
	tamper    func(rw http.ResponseWriter, r *http.Request) bool
	healthed  func(r *http.Request)
	boot      string
	osName    string
	previous  string
	rawHealth string
	scenario  clitest.Scenario
	bins      map[cliworker.CLI]string
	state     string
	work      string
	hold      atomic.Value
}

func (n *realNode) serve(rw http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	n.mu.Lock()
	n.seen = append(n.seen, seenRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), body})
	enter, tamper, handler, healthed := n.enter, n.tamper, n.handler, n.healthed
	n.mu.Unlock()
	if r.Method == http.MethodGet && r.URL.Path == "/health" {
		if healthed != nil {
			healthed(r)
		}
		n.health(rw)
		return
	}
	if enter != nil {
		enter(r)
	}
	if tamper != nil && tamper(rw, r) {
		return
	}
	handler.ServeHTTP(rw, r)
}

func (n *realNode) health(rw http.ResponseWriter) {
	n.mu.Lock()
	if n.badHealth {
		n.mu.Unlock()
		rw.WriteHeader(http.StatusInternalServerError)
		return
	}
	clis := map[cliworker.CLI]cliworker.NodeCLI{}
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
		clis[cli] = cliworker.NodeCLI{Found: !n.missing[cli], Version: "1"}
	}
	n.mu.Unlock()
	rw.Header().Set("Content-Type", "application/json")
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.rawHealth != "" {
		_, _ = rw.Write([]byte(n.rawHealth))
		return
	}
	_ = json.NewEncoder(rw).Encode(cliworker.NodeHealth{Version: "v1", Protocol: 1, OS: n.osName, Arch: "amd64", Boot: n.boot, Previous: n.previous, CLIs: clis})
}

func (n *realNode) requests() []seenRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []seenRequest
	for _, r := range n.seen {
		if r.path != "/health" {
			out = append(out, r)
		}
	}
	return out
}

func (n *realNode) count(method, prefix string) int {
	c := 0
	for _, r := range n.requests() {
		if (method == "" || r.method == method) && len(r.path) >= len(prefix) && r.path[:len(prefix)] == prefix {
			c++
		}
	}
	return c
}

func (n *realNode) remote() *cliworker.Remote {
	addr := n.srv.Listener.Addr().String()
	return cliworker.NewRemoteWith(&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		},
	}})
}

func (n *realNode) heldFor(reason nodeactivity.Hold) func() bool {
	return func() bool { return n.hold.Load() == reason }
}

func (n *realNode) spawn() {
	n.t.Helper()
	n.state, n.work = n.t.TempDir(), n.t.TempDir()
	n.open()
}

func (n *realNode) open() {
	n.t.Helper()
	cfg := cliworker.Config{Bins: n.bins, Path: "/usr/bin:/bin", StopGrace: time.Second}
	cfg.Node = &cliworker.NodeMode{StateDir: n.state, WorkDir: n.work, Refuse: nodeactivity.NewHolding(n.heldFor(nodeactivity.Paused), n.heldFor(nodeactivity.UnsafeAccount))}
	w, err := cliworker.New(cfg)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(w.Close)
	n.w = w
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		d, err := w.AccountDirs(n.acct, cli, "")
		if err != nil {
			n.t.Fatal(err)
		}
		clitest.SignIn(n.t, string(cli), d.Config(cli))
		clitest.WriteScenario(n.t, d.Config(cli), n.scenario)
		n.dirs[cli] = d
	}
	h, err := cliworker.NewNodeHandler(w, n.acct)
	if err != nil {
		n.t.Fatal(err)
	}
	n.mu.Lock()
	n.handler = h
	n.mu.Unlock()
}

func (n *realNode) restart(boot string) {
	n.t.Helper()
	n.spawn()
	n.mu.Lock()
	n.boot = boot
	n.mu.Unlock()
}

func (n *realNode) setBoot(boot, osName string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.boot, n.osName = boot, osName
}

func (e *turnEnv) realNode(user int64, scenario clitest.Scenario) *realNode {
	e.t.Helper()
	n := &realNode{e: e, t: e.t, user: user, dirs: map[cliworker.CLI]cliworker.Dirs{}, boot: "boot1", osName: "linux", scenario: scenario, bins: map[cliworker.CLI]string{}}
	for name, path := range clitest.Install(e.t, e.t.TempDir()) {
		n.bins[cliworker.CLI(name)] = path
	}
	n.acct = cliowner.Account{User: user, Identity: e.identity(user)}
	n.spawn()
	n.srv = httptest.NewServer(http.HandlerFunc(n.serve))
	e.t.Cleanup(n.srv.Close)
	n.id = e.addNode(user, e.ws, "Laptop")
	e.link().set(n.id, n.remote())
	return n
}

func (e *turnEnv) accountOnNode(n *realNode, handle string, cli cliworker.CLI, slot int) row {
	e.t.Helper()
	e.addAccount(n.user, cli, slot, "connected")
	c := e.owner
	if n.user == e.other.id {
		c = e.other
	}
	expect(e.t, c.patch(handle, map[string]any{"node_id": n.id}), http.StatusOK)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected', limits = NULL, limits_at = NULL WHERE user_id = ? AND cli = ? AND slot = ?`, n.user, string(cli), slot); err != nil {
		e.t.Fatal(err)
	}
	n.mu.Lock()
	n.seen = nil
	n.mu.Unlock()
	return e.rowOf(n.user, cli, slot)
}

type counted struct {
	userWorker
	starts, finds, stops atomic.Int32
}

func (c *counted) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	c.starts.Add(1)
	return c.userWorker.StartTurn(spec)
}

func (c *counted) FindTurn(user int64, id string) (Turn, bool, error) {
	c.finds.Add(1)
	return c.userWorker.FindTurn(user, id)
}

func (c *counted) StopTurn(user int64, id string) error {
	c.stops.Add(1)
	return c.userWorker.StopTurn(user, id)
}

func (e *turnEnv) idle() {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.svc.mu.Lock()
		n := len(e.svc.watching)
		e.svc.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatal("a login watcher did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *turnEnv) counting() *counted {
	e.idle()
	c := &counted{userWorker: e.svc.worker}
	e.svc.worker = c
	return c
}

func TestATurnOnAComputerStreamsItsEventsAndAnswer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	server := e.counting()
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK || d.Text != "echo: hello" {
		t.Fatalf("done = %+v", d)
	}
	if server.starts.Load() != 0 {
		t.Fatal("the server's worker started a turn of a computer's account")
	}
	if got := e.endKind(fmtID(conv, "t1")); got != "done" {
		t.Fatalf("row ended as %q", got)
	}
	_ = n
}

func fmtID(conv int64, turn string) string { return fmt.Sprintf("c%d-%s", conv, turn) }

func (n *realNode) paths() []string {
	var out []string
	for _, r := range n.requests() {
		out = append(out, r.method+" "+r.path)
	}
	return out
}

func (e *turnEnv) askingTurn(n *realNode, conv int64) (finish func()) {
	e.t.Helper()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	}()
	return func() {
		e.t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			qs, _ := n.w.NodeQuestions(n.acct, conv)
			for _, q := range qs {
				_ = n.w.NodeAnswerQuestion(n.acct, conv, q.ID, true)
			}
			select {
			case <-ended:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				e.t.Fatal("the turn did not end")
			}
		}
	}
}
