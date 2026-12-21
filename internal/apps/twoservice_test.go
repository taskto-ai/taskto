package apps

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func (f *fx) another() *Service {
	f.e.t.Helper()
	s := New(f.e.db, f.e.s.access).WithPlatform(Platform{Boards: f.boards, Docs: f.docs})
	s.clock = f.e.s.clock
	return s
}

type performs struct {
	mu   sync.Mutex
	seen map[int64]int
}

func (p *performs) count(kinds ...string) func(effectRow) error {
	return func(e effectRow) error {
		for _, k := range kinds {
			if e.kind == k {
				p.mu.Lock()
				defer p.mu.Unlock()
				if p.seen == nil {
					p.seen = map[int64]int{}
				}
				p.seen[e.id]++
			}
		}
		return nil
	}
}

func (p *performs) total() (effects, runs int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.seen {
		effects++
		runs += n
	}
	return effects, runs
}

func TestTwoServicesRunEachEffectOfTheOutboxOnce(t *testing.T) {
	f := newFX(t)
	second := f.another()
	const submissions = 8
	for i := range submissions {
		f.mustSubmit(f.alice, fmt.Sprintf("op-two-%04d", i), fmt.Sprintf("Gate %d", i), "fail")
	}
	var first, other performs
	f.e.s.hooks.afterWork = first.count(EffectCreateCard, EffectCreateDocument)
	second.hooks.afterWork = other.count(EffectCreateCard, EffectCreateDocument)

	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for _, s := range []*Service{f.e.s, second} {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			s.drain(f.ctx())
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	f.later(time.Hour)
	f.e.s.drain(f.ctx())

	a, aRuns := first.total()
	b, bRuns := other.total()
	if a+b != 2*submissions || aRuns+bRuns != 2*submissions {
		t.Fatalf("%d + %d effects and %d + %d runs of cards and documents, want %d of each: an effect ran on both services", a, b, aRuns, bRuns, 2*submissions)
	}
	for id, n := range first.seen {
		if n+other.seen[id] != 1 {
			t.Fatalf("effect %d ran %d times across two services", id, n+other.seen[id])
		}
	}
	if n := len(f.cards()); n != submissions {
		t.Fatalf("%d cards for %d submissions", n, submissions)
	}
	if got := f.count(`SELECT count(*) FROM app_effects WHERE state <> 'done'`); got != 0 {
		t.Fatalf("%d effects are not done", got)
	}
}

func TestAnEffectWhoseLeaseRanOutIsTakenByOneOfTwoServicesAndNoSoonerThanItsLease(t *testing.T) {
	f := newFX(t)
	second := f.another()
	f.mustSubmit(f.alice, "op-two-lease", "East gate", "fail")
	var runs performs
	second.hooks.afterWork = runs.count(EffectCreateCard)
	f.e.s.hooks.afterWork = runs.count(EffectCreateCard)

	dead, found, err := f.e.s.claim(f.ctx())
	if err != nil || !found {
		t.Fatalf("the worker that dies claimed %v, %v", found, err)
	}
	f.later(leaseTime - time.Second)
	second.drain(f.ctx())
	f.e.s.drain(f.ctx())
	if got := f.count(`SELECT count(*) FROM app_effects WHERE id = ? AND state = 'running'`, dead.id); got != 1 {
		t.Fatalf("the effect was taken before its lease ran out")
	}
	f.later(time.Second)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for _, s := range []*Service{f.e.s, second} {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			s.drain(f.ctx())
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()

	if _, n := runs.total(); n != 1 {
		t.Fatalf("a card was made %d times by the services that took over", n)
	}
	if cards := f.cards(); len(cards) != 1 {
		t.Fatalf("cards = %+v, want one", cards)
	}
}

func TestAStaleHoldersFailureDoesNotTouchAnEffectTheCurrentHolderStillRuns(t *testing.T) {
	f := newFX(t)
	second := f.another()
	f.mustSubmit(f.alice, "op-two-stale", "East gate", "fail")
	staleIn, staleRelease := make(chan struct{}, 1), make(chan struct{})
	f.e.s.hooks.afterWork = func(e effectRow) error {
		if e.kind != EffectCreateCard {
			return nil
		}
		staleIn <- struct{}{}
		<-staleRelease
		return errors.New("a late failure")
	}
	currentIn, currentRelease := make(chan struct{}, 1), make(chan struct{})
	second.hooks.afterWork = func(e effectRow) error {
		if e.kind != EffectCreateCard {
			return nil
		}
		currentIn <- struct{}{}
		<-currentRelease
		return nil
	}
	cardState := func() (state string, attempts int) {
		f.e.t.Helper()
		if err := f.e.db.QueryRow(`SELECT state, attempts FROM app_effects WHERE kind = ?`, EffectCreateCard).Scan(&state, &attempts); err != nil {
			f.e.t.Fatal(err)
		}
		return state, attempts
	}

	staleDone, currentDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(staleDone)
		f.e.s.drain(f.ctx())
	}()
	<-staleIn
	f.later(leaseTime + time.Second)
	go func() {
		defer close(currentDone)
		second.drain(f.ctx())
	}()
	<-currentIn

	close(staleRelease)
	<-staleDone
	if state, attempts := cardState(); state != StateRunning || attempts != 2 {
		t.Fatalf("card effect %s after %d tries: a stale holder's failure changed an effect another holder still runs", state, attempts)
	}
	close(currentRelease)
	<-currentDone

	card := only(t, f.effects(f.alice, ""), EffectCreateCard)
	if card.Status != StateDone || card.Error != nil {
		t.Fatalf("card effect %+v", card)
	}
	if cards := f.cards(); len(cards) != 1 || card.Result["card_id"] != float64(cards[0].ID) {
		t.Fatalf("cards = %+v, result %+v: the stale holder made or recorded another", cards, card.Result)
	}
}
