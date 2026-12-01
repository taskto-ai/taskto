package conversations

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

type gatedCreate struct {
	*fakeRuntime
	inside    atomic.Int64
	entered   chan struct{}
	release   chan struct{}
	onlyFirst bool
	first     atomic.Bool
}

func newGatedCreate(rt *fakeRuntime, onlyFirst bool) *gatedCreate {
	return &gatedCreate{fakeRuntime: rt, entered: make(chan struct{}, 64), release: make(chan struct{}), onlyFirst: onlyFirst}
}

func (g *gatedCreate) CreateConversationOn(ctx context.Context, model agentrt.ModelRef) (int64, error) {
	return g.CreateConversationKeyed(ctx, model, "")
}

func (g *gatedCreate) CreateConversationKeyed(ctx context.Context, model agentrt.ModelRef, key string) (int64, error) {
	if g.onlyFirst && !g.first.CompareAndSwap(false, true) {
		return g.fakeRuntime.CreateConversationKeyed(ctx, model, key)
	}
	g.inside.Add(1)
	defer g.inside.Add(-1)
	g.entered <- struct{}{}
	<-g.release
	return g.fakeRuntime.CreateConversationKeyed(ctx, model, key)
}

func (e *env) usersOfKey(key string) int {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	if g := e.svc.originGuards[key]; g != nil {
		return g.users
	}
	return 0
}

func (e *env) keysHeld() int {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	return len(e.svc.originGuards)
}

func (e *env) runtimeConversations() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return len(e.rt.created)
}

func (e *env) turnsSubmitted() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	turns := 0
	for _, inputs := range e.rt.inputs {
		turns += len(inputs)
	}
	return turns
}

type startResult struct {
	started Started
	err     error
}

func startAsync(svc *Service, ctx context.Context, st Start) <-chan startResult {
	out := make(chan startResult, 1)
	go func() {
		started, err := svc.Start(ctx, st)
		out <- startResult{started, err}
	}()
	return out
}

func within(t *testing.T, what string, ch <-chan startResult) startResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not end", what)
		return startResult{}
	}
}

func TestConcurrentStartsOfOneKeyMakeOneRuntimeConversationAndOneTurn(t *testing.T) {
	const starts = 8
	e := newEnv(t, false)
	owner, workspace := e.setup()
	gate := newGatedCreate(e.rt, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:210", RoutineID: 3}}
	begin := make(chan struct{})
	results := make([]startResult, starts)
	var done sync.WaitGroup
	for i := range starts {
		done.Add(1)
		go func() {
			defer done.Done()
			<-begin
			started, err := e.svc.Start(context.Background(), st)
			results[i] = startResult{started, err}
		}()
	}
	close(begin)
	waitFor(t, "every start to be held at the runtime or at the key's lock", func() bool {
		return int(gate.inside.Load())+max(e.usersOfKey(st.Origin.Key)-1, 0) == starts
	})
	close(gate.release)
	done.Wait()
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("start %d = %v", i, r.err)
		}
		if r.started.Conversation.ID != results[0].started.Conversation.ID || r.started.Submission != results[0].started.Submission {
			t.Fatalf("start %d = %+v, start 0 = %+v", i, r.started, results[0].started)
		}
	}
	if got := e.runtimeConversations(); got != 1 {
		t.Fatalf("the runtime made %d conversations for one key, want 1", got)
	}
	if got := e.countRows(`SELECT COUNT(*) FROM conversations`); got != 1 {
		t.Fatalf("%d conversation rows, want 1", got)
	}
	if got := e.turnsSubmitted(); got != 1 {
		t.Fatalf("the runtime started %d turns, want 1: %v", got, e.rt.inputs)
	}
	if got := e.keysHeld(); got != 0 {
		t.Fatalf("%d key locks are still kept", got)
	}
}

func TestAStartWaitingForTheKeyEndsWithItsContextAndCreatesNothing(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	gate := newGatedCreate(e.rt, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:211", AppID: 2}}
	holder := startAsync(e.svc, context.Background(), st)
	<-gate.entered
	ctx, cancel := context.WithCancel(context.Background())
	waiter := startAsync(e.svc, ctx, st)
	waitFor(t, "the second start to wait for the key", func() bool { return e.usersOfKey(st.Origin.Key) == 2 })
	cancel()
	if r := within(t, "the cancelled start", waiter); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("the cancelled start = %+v, %v", r.started, r.err)
	}
	if got := e.usersOfKey(st.Origin.Key); got != 1 {
		t.Fatalf("%d starts hold or wait for the key after the cancel, want the holder alone", got)
	}
	close(gate.release)
	if r := within(t, "the holder", holder); r.err != nil {
		t.Fatalf("the holder = %v", r.err)
	}
	if got := e.runtimeConversations(); got != 1 {
		t.Fatalf("the runtime made %d conversations, want 1", got)
	}
	if got := e.turnsSubmitted(); got != 1 {
		t.Fatalf("%d turns, want 1", got)
	}
	if got := e.keysHeld(); got != 0 {
		t.Fatalf("%d key locks are still kept", got)
	}
}

func TestAStartOfAnotherKeyIsNotHeldByAStartCreatingItsConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	gate := newGatedCreate(e.rt, true)
	e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	slow := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:212", AppID: 2}}
	other := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:213", AppID: 2}}
	held := startAsync(e.svc, context.Background(), slow)
	<-gate.entered
	if r := within(t, "the start of another key", startAsync(e.svc, context.Background(), other)); r.err != nil {
		t.Fatalf("the start of another key = %v", r.err)
	}
	close(gate.release)
	if r := within(t, "the held start", held); r.err != nil {
		t.Fatalf("the held start = %v", r.err)
	}
	if got := e.runtimeConversations(); got != 2 {
		t.Fatalf("the runtime made %d conversations for two keys, want 2", got)
	}
}

func TestAStartThatFailsToCreateItsConversationFreesTheKeyForTheRetry(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:214", RoutineID: 3}}
	e.rt.mu.Lock()
	e.rt.err = errors.New("the runtime is down")
	e.rt.mu.Unlock()
	if r := within(t, "the failing start", startAsync(e.svc, context.Background(), st)); !errors.Is(r.err, ErrRuntimeDown) {
		t.Fatalf("the failing start = %v", r.err)
	}
	if got := e.keysHeld(); got != 0 {
		t.Fatalf("%d key locks are still kept after the failure", got)
	}
	e.rt.mu.Lock()
	e.rt.err = nil
	e.rt.mu.Unlock()
	if r := within(t, "the retry", startAsync(e.svc, context.Background(), st)); r.err != nil {
		t.Fatalf("the retry = %v", r.err)
	}
	if got := e.runtimeConversations(); got != 1 {
		t.Fatalf("the runtime made %d conversations, want 1", got)
	}
}

func TestAnotherPersonsStartOfAKeyBeingClaimedCreatesNoRuntimeConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	member := e.invite(owner, workspace, "member@example.com")
	gate := newGatedCreate(e.rt, true)
	e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:215", AppID: 2}}
	stolen := st
	stolen.User = member.id
	holder := startAsync(e.svc, context.Background(), st)
	<-gate.entered
	thief := startAsync(e.svc, context.Background(), stolen)
	waitFor(t, "the other person's start to wait for the key", func() bool { return e.usersOfKey(st.Origin.Key) == 2 })
	close(gate.release)
	if r := within(t, "the other person's start", thief); !errors.Is(r.err, ErrOrigin) {
		t.Fatalf("the other person's start = %+v, %v", r.started, r.err)
	}
	if r := within(t, "the holder", holder); r.err != nil {
		t.Fatalf("the holder = %v", r.err)
	}
	if got := e.runtimeConversations(); got != 1 {
		t.Fatalf("the runtime made %d conversations, want 1", got)
	}
	if got := e.turnsSubmitted(); got != 1 {
		t.Fatalf("%d turns, want 1", got)
	}
}

func TestConcurrentStartsOfAConversationArchivedBeforeTheirSubmitSubmitNothing(t *testing.T) {
	const starts = 4
	e := newEnv(t, false)
	owner, workspace := e.setup()
	var archive sync.Once
	e.svc.userLanguage = func(context.Context, int64) string {
		archive.Do(func() {
			if _, err := e.db.Exec(`UPDATE conversations SET archived_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE origin = 'routine-run:216'`); err != nil {
				t.Error(err)
			}
		})
		return ""
	}
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:216", RoutineID: 3}}
	begin := make(chan struct{})
	errs := make([]error, starts)
	var done sync.WaitGroup
	for i := range starts {
		done.Add(1)
		go func() {
			defer done.Done()
			<-begin
			_, errs[i] = e.svc.Start(context.Background(), st)
		}()
	}
	close(begin)
	done.Wait()
	for i, err := range errs {
		if !errors.Is(err, ErrArchived) {
			t.Fatalf("start %d = %v, want the archived refusal", i, err)
		}
	}
	if got := e.turnsSubmitted(); got != 0 {
		t.Fatalf("%d turns went into an archived conversation: %v", got, e.rt.inputs)
	}
	if got := e.runtimeConversations(); got != 1 {
		t.Fatalf("the runtime made %d conversations, want 1", got)
	}
}
