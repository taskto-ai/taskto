//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

type countedWorker struct {
	mu    sync.Mutex
	asked atomic.Int32
	down  bool
	set   map[cliworker.CLI]bool
}

func (c *countedWorker) answer(real http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/available" {
			real.ServeHTTP(w, r)
			return
		}
		c.asked.Add(1)
		c.mu.Lock()
		down, set := c.down, c.set
		c.mu.Unlock()
		if down {
			http.Error(w, `{"error":"down","code":"down"}`, http.StatusServiceUnavailable)
			return
		}
		if set == nil {
			real.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(set)
	})
}

func (c *countedWorker) offer(set map[cliworker.CLI]bool, down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set, c.down = set, down
}

func (c *countedWorker) requests() int { return int(c.asked.Load()) }

func (e *env) countedRemote() *countedWorker {
	e.t.Helper()
	dir, err := os.MkdirTemp("", "cnt")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		e.t.Fatal(err)
	}
	counted := &countedWorker{}
	srv := &http.Server{Handler: counted.answer(e.worker.Handler()), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	e.t.Cleanup(func() { _ = srv.Close() })
	e.swappable().use(RemoteWorker(cliworker.NewRemote(sock)))
	return counted
}

func cliChoices(clis ...cliworker.CLI) []providers.Choice {
	var out []providers.Choice
	for _, cli := range clis {
		out = append(out, providers.Choice{Provider: providers.CLIProviderPrefix + string(cli), Name: cli.Name(), Scope: providers.ScopeCLI, Models: everyModel})
	}
	return out
}

var fourCLIs = []cliworker.CLI{cliworker.Codex, cliworker.Claude, cliworker.Grok, cliworker.OpenCode}

func (e *turnEnv) askingAs(c *client) conversations.Principal {
	e.t.Helper()
	conv := e.conversation(c)
	return conversations.Principal{Conversation: conv, AgentConversation: conv, Workspace: e.ws, User: c.id}
}

func providerIDs(choices []providers.Choice) []string {
	out := []string{}
	for _, c := range choices {
		out = append(out, c.Provider)
	}
	return out
}

func (e *turnEnv) mixedAccounts() {
	e.t.Helper()
	e.connectedOwn(e.other, "connected")
	e.owner.addShared(e.ws, cliworker.Codex, newProvider(e.t).URL)
}

func TestListingModelsAsksTheWorkerOnceForEveryCLI(t *testing.T) {
	e := newTurnEnv(t)
	e.mixedAccounts()
	p := e.askingAs(e.other)
	local, err := e.svc.RunnableChoices(context.Background(), p, cliChoices(fourCLIs...), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"cli-codex", "cli-claude"}; !slices.Equal(providerIDs(local), want) {
		t.Fatalf("this server alone offers %v, want %v", providerIDs(local), want)
	}
	counted := e.countedRemote()
	remote, err := e.svc.RunnableChoices(context.Background(), p, cliChoices(fourCLIs...), nil)
	if err != nil {
		t.Fatal(err)
	}
	if counted.requests() != 1 {
		t.Fatalf("four candidates took %d requests to the worker, want 1", counted.requests())
	}
	if !slices.Equal(providerIDs(remote), providerIDs(local)) {
		t.Fatalf("a remote worker offers %v, this server alone offers %v", providerIDs(remote), providerIDs(local))
	}
	for i := range remote {
		if len(remote[i].Models) != len(local[i].Models) {
			t.Fatalf("%s offers %v, want %v", remote[i].Provider, remote[i].Models, local[i].Models)
		}
	}
}

func TestAnOperatorModelThatWinsAsksTheWorkerNothing(t *testing.T) {
	e := newTurnEnv(t)
	e.mixedAccounts()
	counted := e.countedRemote()
	operator := providers.Choice{Provider: "script", Scope: providers.ScopeInstance, Models: []providers.ModelChoice{{ID: "script-1"}}}
	all := append([]providers.Choice{operator}, cliChoices(fourCLIs...)...)
	got, err := e.svc.RunnableChoices(context.Background(), e.askingAs(e.other), all, func(c providers.Choice) bool { return c.Scope == providers.ScopeInstance })
	if err != nil {
		t.Fatal(err)
	}
	if counted.requests() != 0 || !slices.Equal(providerIDs(got), []string{"script"}) {
		t.Fatalf("an operator model that wins took %d requests and listed %v", counted.requests(), providerIDs(got))
	}
	full, err := e.svc.RunnableChoices(context.Background(), e.askingAs(e.other), all, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"script", "cli-codex", "cli-claude"}; counted.requests() != 1 || !slices.Equal(providerIDs(full), want) {
		t.Fatalf("the whole list took %d requests and is %v, want one and %v", counted.requests(), providerIDs(full), want)
	}
}

func TestAFailingWorkerOffersNoCLIAndIsAskedOnce(t *testing.T) {
	e := newTurnEnv(t)
	e.mixedAccounts()
	counted := e.countedRemote()
	counted.offer(nil, true)
	got, err := e.svc.RunnableChoices(context.Background(), e.askingAs(e.other), cliChoices(fourCLIs...), nil)
	if err != nil || len(got) != 0 || counted.requests() != 1 {
		t.Fatalf("a failing worker listed %v after %d requests: %v", providerIDs(got), counted.requests(), err)
	}
	if _, err := e.svc.cliAvailable(context.Background(), cliworker.Claude); !outage(err) {
		t.Fatalf("a failing worker's availability = %v, want an outage", err)
	}
	counted.offer(nil, false)
	got, err = e.svc.RunnableChoices(context.Background(), e.askingAs(e.other), cliChoices(fourCLIs...), nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("the worker came back and listed %v: %v", providerIDs(got), err)
	}
}

func TestEveryRequestAsksTheWorkerAgainForItsOwnUser(t *testing.T) {
	e := newTurnEnv(t)
	e.mixedAccounts()
	e.connectedOwn(e.owner, "connected")
	counted := e.countedRemote()
	ask := func(c *client) []string {
		got, err := e.svc.RunnableChoices(context.Background(), e.askingAs(c), cliChoices(fourCLIs...), nil)
		if err != nil {
			t.Fatal(err)
		}
		return providerIDs(got)
	}
	all := map[cliworker.CLI]bool{cliworker.Claude: true, cliworker.Codex: true}
	counted.offer(all, false)
	first, second := ask(e.other), ask(e.owner)
	if counted.requests() != 2 {
		t.Fatalf("two users took %d requests, want one each", counted.requests())
	}
	if !slices.Equal(first, []string{"cli-codex", "cli-claude"}) || !slices.Equal(second, []string{"cli-claude"}) && !slices.Equal(second, []string{"cli-codex", "cli-claude"}) {
		t.Fatalf("lists %v and %v", first, second)
	}
	counted.offer(map[cliworker.CLI]bool{cliworker.Claude: true}, false)
	if again := ask(e.other); counted.requests() != 3 || !slices.Equal(again, []string{"cli-claude"}) {
		t.Fatalf("a later call listed %v after %d requests: an earlier answer was kept", again, counted.requests())
	}
	counted.offer(all, false)
	if again := ask(e.other); counted.requests() != 4 || !slices.Equal(again, first) {
		t.Fatalf("the worker's change back listed %v after %d requests, want %v", again, counted.requests(), first)
	}
	for i := 0; i < 3; i++ {
		if again := ask(e.other); !slices.Equal(again, first) {
			t.Fatalf("the order changed: %v, want %v", again, first)
		}
	}
}

type blockedWorker struct {
	Worker
	seen  atomic.Int32
	ended chan error
}

func (b *blockedWorker) AvailabilityMap(ctx context.Context) (map[cliworker.CLI]bool, error) {
	b.seen.Add(1)
	<-ctx.Done()
	b.ended <- ctx.Err()
	return nil, ctx.Err()
}

func TestTheRequestsCancellationReachesTheWorker(t *testing.T) {
	e := newTurnEnv(t)
	e.mixedAccounts()
	p := e.askingAs(e.other)
	blocked := &blockedWorker{Worker: LocalWorker(e.worker), ended: make(chan error, 1)}
	e.swappable().use(blocked)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan []providers.Choice, 1)
	go func() {
		got, _ := e.svc.RunnableChoices(ctx, p, cliChoices(fourCLIs...), nil)
		done <- got
	}()
	for blocked.seen.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Fatalf("a cancelled request listed %v", providerIDs(got))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request outlived its context")
	}
	if err := <-blocked.ended; err == nil {
		t.Fatal("the worker was not told the request was cancelled")
	}
	if blocked.seen.Load() != 1 {
		t.Fatalf("the worker was asked %d times, want once", blocked.seen.Load())
	}
}

func TestTheCLIsOfferedToTheAgentAreReadFromTheWorkerOnce(t *testing.T) {
	e := newTurnEnv(t)
	local := map[string]bool{}
	for _, p := range e.svc.Providers() {
		local[p.CLI] = true
	}
	counted := e.countedRemote()
	remote := map[string]bool{}
	for _, p := range e.svc.Providers() {
		remote[p.CLI] = true
	}
	if counted.requests() != 1 || len(remote) != len(local) || len(local) == 0 {
		t.Fatalf("the offer took %d requests and lists %v, this server alone lists %v", counted.requests(), remote, local)
	}
	for cli := range local {
		if !remote[cli] {
			t.Fatalf("%s is missing from %v", cli, remote)
		}
	}
	counted.offer(nil, true)
	if got := e.svc.Providers(); len(got) != 0 || counted.requests() != 2 {
		t.Fatalf("a failing worker offers %v after %d requests, want nothing after one more", got, counted.requests())
	}
}

func TestAQueueOfSharedAccountsAsksTheWorkerOnce(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	a := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	b := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	e.setMode(e.other, "shared")
	e.other.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"shared": a.ID}, {"shared": b.ID}}})
	pr := e.askingAs(e.other)
	counted := e.countedRemote()
	cands, err := e.svc.candidates(context.Background(), pr)
	if err != nil || len(cands) != 2 || counted.requests() != 1 {
		t.Fatalf("two queued accounts gave %d candidates after %d requests: %v", len(cands), counted.requests(), err)
	}
	counted.offer(map[cliworker.CLI]bool{}, false)
	if cands, err = e.svc.candidates(context.Background(), pr); err != nil || len(cands) != 0 || counted.requests() != 2 {
		t.Fatalf("with no CLI installed there are %d candidates after %d requests: %v", len(cands), counted.requests(), err)
	}
}
