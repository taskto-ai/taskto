package integrations

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/inbound"
)

func runConcurrently(fns ...func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for _, fn := range fns {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func (r *rig) another() *Service {
	r.t.Helper()
	return New(NewStore(r.db, r.key), Options{PublicURL: hookOrigin, Now: r.clock.Now})
}

func (a *applier) ids() map[int64]int {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[int64]int{}
	for _, ev := range a.seen {
		out[ev.ID]++
	}
	return out
}

func TestTwoServicesApplyEachEventOnce(t *testing.T) {
	r := newRig(t)
	ids := r.put(20)
	a, b := &applier{}, &applier{}
	second := r.another()
	r.svc.SetApplier(a)
	second.SetApplier(b)
	runConcurrently(func() { r.svc.drainEvents(context.Background()) }, func() { second.drainEvents(context.Background()) })

	seenA, seenB := a.ids(), b.ids()
	for _, id := range ids {
		if n := seenA[id] + seenB[id]; n != 1 {
			t.Fatalf("event %d was applied %d times across two services", id, n)
		}
		if state, attempts, _, _ := r.state(id); state != EventApplied || attempts != 1 {
			t.Fatalf("event %d: %s after %d tries", id, state, attempts)
		}
	}
	if len(seenA)+len(seenB) != len(ids) {
		t.Fatalf("%d + %d events applied, want %d", len(seenA), len(seenB), len(ids))
	}
}

func TestAnEventLeaseThatRanOutIsTakenByOneOfTwoServicesAndNoSoonerThanItsLease(t *testing.T) {
	r := newRig(t)
	id := r.put(1)[0]
	a, b := &applier{}, &applier{}
	second := r.another()
	r.svc.SetApplier(a)
	second.SetApplier(b)
	if _, _, found, err := r.svc.claimEvent(context.Background()); err != nil || !found {
		t.Fatalf("the worker that dies claimed %v, %v", found, err)
	}
	claimed := r.clock.Now()

	for a.count()+b.count() == 0 {
		r.clock.Advance(eventPoll)
		if r.clock.Now().Sub(claimed) > eventLease+eventPoll {
			t.Fatalf("an event was not taken within a lease and a poll (%s)", eventLease+eventPoll)
		}
		runConcurrently(func() { r.svc.drainEvents(context.Background()) }, func() { second.drainEvents(context.Background()) })
	}
	if took := r.clock.Now().Sub(claimed); took < eventLease {
		t.Fatalf("an event was taken after %s, before its lease of %s ran out", took, eventLease)
	}
	if n := a.count() + b.count(); n != 1 {
		t.Fatalf("an event whose lease ran out was applied %d times", n)
	}
	if state, attempts, _, _ := r.state(id); state != EventApplied || attempts != 2 {
		t.Fatalf("event: %s after %d tries", state, attempts)
	}
}

func TestAStaleEventHoldersFailureDoesNotTouchAnEventTheCurrentHolderStillApplies(t *testing.T) {
	r := newRig(t)
	id := r.put(1)[0]
	staleIn, staleRelease := make(chan struct{}, 1), make(chan struct{})
	stale := &applier{fn: func(StoredEvent) error {
		staleIn <- struct{}{}
		<-staleRelease
		return errors.New("a late failure")
	}}
	currentIn, currentRelease := make(chan struct{}, 1), make(chan struct{})
	current := &applier{fn: func(StoredEvent) error {
		currentIn <- struct{}{}
		<-currentRelease
		return nil
	}}
	second := r.another()
	r.svc.SetApplier(stale)
	second.SetApplier(current)

	staleDone, currentDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(staleDone)
		r.svc.drainEvents(context.Background())
	}()
	<-staleIn
	r.clock.Advance(eventLease + time.Second)
	go func() {
		defer close(currentDone)
		second.drainEvents(context.Background())
	}()
	<-currentIn

	close(staleRelease)
	<-staleDone
	if state, attempts, code, _ := r.state(id); state != EventRunning || attempts != 2 || code != "" {
		t.Fatalf("a stale holder's failure changed an event another holder still applies: %s after %d tries, code %q", state, attempts, code)
	}
	close(currentRelease)
	<-currentDone
	if state, _, code, _ := r.state(id); state != EventApplied || code != "" {
		t.Fatalf("the current holder could not finish: %s, code %q", state, code)
	}
}

func (r *msgRig) another() (*Service, *fakeWriter) {
	r.t.Helper()
	s := New(NewStore(r.db, r.key), Options{PublicURL: hookOrigin, Now: r.clock.Now})
	w := &fakeWriter{db: r.db}
	s.UseMessages(w, r.targets)
	return s, w
}

func (f *fakeWriter) ids() map[int64]int {
	out := map[int64]int{}
	for _, c := range f.called() {
		out[c.MessageID]++
	}
	return out
}

func TestTwoServicesWriteEachMessageOnce(t *testing.T) {
	r := newMsgRig(t)
	names := []string{"m-1", "m-2", "m-3", "m-4", "m-5", "m-6", "m-7", "m-8", "m-9", "m-10", "m-11", "m-12"}
	r.deliver(names...)
	second, writer := r.another()
	runConcurrently(func() { r.svc.drainMessages(context.Background()) }, func() { second.drainMessages(context.Background()) })

	first, other := r.writer.ids(), writer.ids()
	rows := r.rows()
	if len(rows) != len(names) || len(first)+len(other) != len(names) {
		t.Fatalf("%d rows, %d + %d messages written, want %d", len(rows), len(first), len(other), len(names))
	}
	for id, n := range first {
		if n+other[id] != 1 {
			t.Fatalf("message %d was written %d times across two services", id, n+other[id])
		}
	}
	for _, m := range rows {
		if m.State != EventApplied || m.Attempts != 1 {
			t.Fatalf("message %+v", m)
		}
	}
	if r.written() != len(names) {
		t.Fatalf("%d rows written for %d messages", r.written(), len(names))
	}
}

func TestAMessageLeaseThatRanOutIsTakenByOneOfTwoServicesWithinALeaseAndAPoll(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	second, writer := r.another()
	if _, found, err := r.svc.claimMessage(context.Background()); err != nil || !found {
		t.Fatalf("the worker that dies claimed %v, %v", found, err)
	}
	claimed := r.clock.Now()
	for len(r.writer.called())+len(writer.called()) == 0 {
		r.clock.Advance(eventPoll)
		if r.clock.Now().Sub(claimed) > eventLease+eventPoll {
			t.Fatalf("a message was not taken within a lease and a poll (%s)", eventLease+eventPoll)
		}
		runConcurrently(func() { r.svc.drainMessages(context.Background()) }, func() { second.drainMessages(context.Background()) })
	}
	if took := r.clock.Now().Sub(claimed); took < eventLease {
		t.Fatalf("a message was taken after %s, before its lease of %s ran out", took, eventLease)
	}
	if n := len(r.writer.called()) + len(writer.called()); n != 1 {
		t.Fatalf("a message whose lease ran out was written %d times", n)
	}
	if m := r.only(); m.State != EventApplied || m.Attempts != 2 || r.written() != 1 {
		t.Fatalf("message %+v, %d written", m, r.written())
	}
}

func TestAStaleMessageHoldersWriteIsRolledBackWhileTheCurrentHolderStillRuns(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	staleIn, staleRelease := make(chan struct{}, 1), make(chan struct{})
	var committed int
	r.writer.before = func(inbound.Write) {
		staleIn <- struct{}{}
		<-staleRelease
	}
	r.writer.after = func(inbound.Write) { committed++ }
	second, writer := r.another()
	currentIn, currentRelease := make(chan struct{}, 1), make(chan struct{})
	writer.before = func(inbound.Write) {
		currentIn <- struct{}{}
		<-currentRelease
	}

	staleDone, currentDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(staleDone)
		r.svc.drainMessages(context.Background())
	}()
	<-staleIn
	r.clock.Advance(eventLease + time.Second)
	go func() {
		defer close(currentDone)
		second.drainMessages(context.Background())
	}()
	<-currentIn

	close(staleRelease)
	<-staleDone
	if committed != 0 || r.written() != 0 {
		t.Fatalf("the stale holder's write committed %d times and left %d rows", committed, r.written())
	}
	if m := r.only(); m.State != "running" || m.Lease != 2 {
		t.Fatalf("a stale holder changed a message another holder still runs: %+v", m)
	}
	close(currentRelease)
	<-currentDone
	if m := r.only(); m.State != EventApplied || m.Attempts != 2 || r.written() != 1 {
		t.Fatalf("message %+v with %d written", m, r.written())
	}
}
