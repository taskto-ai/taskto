package computermodels

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/providers"
)

func (c *computers) ModelUnread(_ context.Context, _, _ int64, model string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.known[model], nil
}

func (c *computers) LoadModel(ctx context.Context, _, _ int64, model string) error {
	c.mu.Lock()
	c.loads = append(c.loads, model)
	load := c.load
	c.mu.Unlock()
	if load == nil {
		return nil
	}
	return load(ctx)
}

func (c *computers) loaded() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.loads...)
}

type loadRig struct {
	*rig
	s *Service
}

func newLoadRig(t *testing.T) *loadRig {
	t.Helper()
	return newLoadRigWaiting(t, soon)
}

func newLoadRigWaiting(t *testing.T, first time.Duration) *loadRig {
	t.Helper()
	r := newRig(t)
	s := New(Options{DB: r.db, Policy: agentpolicy.New(r.db), Computers: r.computers, Recheck: 10 * time.Millisecond, FirstWait: first})
	t.Cleanup(s.Close)
	return &loadRig{r, s}
}

func (l *loadRig) choose(conversation int64, model string) {
	l.s.ModelChosen(l.t.Context(), conversation, 1, own, model)
}

func (l *loadRig) wants(what string, loads int) {
	l.t.Helper()
	l.s.running.Wait()
	if got := l.computers.loaded(); len(got) != loads {
		l.t.Errorf("%s: %v was loaded, want %d", what, got, loads)
	}
}

func (l *loadRig) loadsForever() (left <-chan struct{}) {
	gone := make(chan struct{}, 8)
	l.computers.set(func() {
		l.computers.load = func(ctx context.Context) error {
			<-ctx.Done()
			gone <- struct{}{}
			return ctx.Err()
		}
	})
	return gone
}

func TestAChosenModelIsLoadedOnceAndNotWhenItsContextIsKnown(t *testing.T) {
	l := newLoadRig(t)
	l.computers.set(func() { l.computers.known = map[string]bool{"seen": true} })
	l.choose(mine, "seen")
	l.wants("a known context", 0)
	l.choose(mine, "qwen")
	l.wants("a new model", 1)
	for range 5 {
		l.choose(mine, "qwen")
		l.choose(mineToo, "qwen")
	}
	l.wants("a model that never says its context", 1)
	l.choose(routine, "other")
	l.wants("a routine's chat", 2)
}

func TestNothingIsLoadedForAnyoneWhoCouldNotCallTheModel(t *testing.T) {
	l := newLoadRig(t)
	for _, conversation := range []int64{fromApp, fromChild, others, held, 99} {
		l.choose(conversation, "qwen")
	}
	l.s.ModelChosen(t.Context(), others, 2, own, "qwen")
	l.s.ModelChosen(t.Context(), mine, 2, providers.ComputerProvider(2, computer), "qwen")
	l.s.ModelChosen(t.Context(), mine, 1, providers.ComputerProvider(1, computer+1), "qwen")
	l.s.ModelChosen(t.Context(), mine, 1, "ws1-gateway", "qwen")
	l.exec(`INSERT INTO agent_policies(workspace_id,version,deny_personal_providers,updated_at) VALUES(1,1,1,'2026-01-01T00:00:00.000Z')`)
	l.choose(mine, "qwen")
	l.exec(`DELETE FROM agent_policies`)
	l.computers.set(func() { l.computers.err = nodes.ErrModelRefused })
	l.choose(mine, "qwen")
	l.computers.set(func() { l.computers.err = nil })
	l.exec(`INSERT INTO conversation_members(conversation_id,user_id,role,added_by) VALUES(?,2,'participant',1)`, mine)
	l.choose(mine, "qwen")
	l.wants("nobody allowed", 0)
	l.choose(mineToo, "qwen")
	l.wants("the owner's own", 1)
}

func TestALoadTakesAPlaceAmongTheComputersCalls(t *testing.T) {
	l := newLoadRig(t)
	for range callsPerComputer {
		l.s.take(computer)
	}
	l.choose(mine, "qwen")
	l.wants("a busy computer", 0)
	for range callsPerComputer {
		l.s.release(computer)
	}
	left := l.loadsForever()
	l.choose(mine, "qwen")
	for range callsPerComputer - 1 {
		if !l.s.take(computer) {
			t.Fatal("no place is left beside a load")
		}
	}
	if l.s.take(computer) {
		t.Error("a load takes no place")
	}
	l.s.Close()
	l.wasLeft(left)
}

func TestChoosingAgainAndAgainNeverPilesUp(t *testing.T) {
	l := newLoadRig(t)
	left := l.loadsForever()
	l.choose(mine, "a")
	l.choose(mine, "b")
	l.wasLeft(left)
	for range 10 {
		l.choose(mine, "a")
		l.choose(mine, "b")
	}
	if n := len(l.s.loads); n > 1 {
		t.Errorf("%d loads at once", n)
	}
	l.s.ModelChosen(t.Context(), mine, 1, "ws1-gateway", "elsewhere")
	l.wants("a person who can't decide", loadsPerComputer)
	if l.s.loadingFor(mine) != nil || len(l.s.calls) != 0 {
		t.Errorf("a load is left behind: %v", l.s.calls)
	}
}

func TestALoadEndsWhenItsAccessDoes(t *testing.T) {
	for name, end := range map[string]func(l *loadRig){
		"the computer is unpaired": func(l *loadRig) { l.computers.set(func() { l.computers.err = nodes.ErrModelRefused }) },
		"the switch is another":    func(l *loadRig) { l.computers.set(func() { l.computers.id = 2 }) },
		"the conversation is archived": func(l *loadRig) {
			l.exec(`UPDATE conversations SET archived_at='2026-01-01T00:00:00Z' WHERE id=?`, mine)
		},
		"the account is disabled": func(l *loadRig) { l.exec(`UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`) },
		"the policy changed": func(l *loadRig) {
			l.exec(`INSERT INTO agent_policies(workspace_id,version,deny_personal_providers,updated_at) VALUES(1,1,1,'2026-01-01T00:00:00.000Z')`)
		},
		"the server stops": func(l *loadRig) { l.s.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLoadRig(t)
			left := l.loadsForever()
			l.choose(mine, "qwen")
			end(l)
			l.wasLeft(left)
			l.s.running.Wait()
		})
	}
}

func TestAFailedLoadIsTriedAgainOnlyWhenTheProgramWasNeverAsked(t *testing.T) {
	l := newLoadRig(t)
	fails := func(err error) {
		l.computers.set(func() { l.computers.load = func(context.Context) error { return err } })
	}
	fails(nodemodels.ErrOffline)
	l.choose(mine, "qwen")
	l.wants("an offline computer", 1)
	fails(errors.New("the program failed"))
	l.choose(mine, "qwen")
	l.wants("the computer is back", 2)
	l.choose(mine, "qwen")
	l.wants("a program that failed", 2)
}

func TestAFirstMessageWaitsForItsOwnLoadAndNotForLong(t *testing.T) {
	l := newLoadRig(t)
	ready := make(chan struct{})
	l.computers.set(func() { l.computers.load = func(context.Context) error { <-ready; return nil } })
	l.choose(mine, "qwen")
	l.s.AwaitModel(t.Context(), mineToo)
	waited := make(chan struct{})
	go func() { l.s.AwaitModel(t.Context(), mine); close(waited) }()
	select {
	case <-waited:
		t.Fatal("a message didn't wait for its model")
	case <-time.After(50 * time.Millisecond):
	}
	gone, leave := context.WithCancel(t.Context())
	leave()
	l.s.AwaitModel(gone, mine)
	close(ready)
	select {
	case <-waited:
	case <-time.After(soon):
		t.Fatal("a message still waits for a loaded model")
	}
	brief := newLoadRigWaiting(t, time.Millisecond)
	left := brief.loadsForever()
	brief.choose(mine, "qwen")
	brief.s.AwaitModel(t.Context(), mine)
	if len(left) != 0 || brief.s.loadingFor(mine) == nil {
		t.Error("the end of the wait ended the load")
	}
}

var _ conversations.ComputerLoads = (*Service)(nil)
