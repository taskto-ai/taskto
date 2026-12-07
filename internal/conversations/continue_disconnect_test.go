package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

type decidingRuntime struct {
	Runtime
	fake    *fakeRuntime
	entered chan struct{}
	answer  chan struct{}

	mu     sync.Mutex
	ended  error
	called bool
}

func (d *decidingRuntime) Continue(ctx context.Context, conv int64, attempt string, revision int64, model agentrt.ModelRef, after int64, opts ...agentrt.ContinueOption) (int64, agentrt.ModelRef, error) {
	d.mu.Lock()
	d.called = true
	d.mu.Unlock()
	close(d.entered)
	by, _ := ctx.Deadline()
	select {
	case <-d.answer:
		d.mu.Lock()
		d.ended = ctx.Err()
		d.mu.Unlock()
		return d.fake.Continue(ctx, conv, attempt, revision, model, after, opts...)
	case <-ctx.Done():
		d.mu.Lock()
		d.ended = ctx.Err()
		d.mu.Unlock()
		go func() {
			select {
			case <-d.answer:
				d.fake.mu.Lock()
				defer d.fake.mu.Unlock()
				_, _, _ = d.fake.admitContinue(conv, attempt, revision, by, model, after)
			case <-time.After(5 * time.Second):
			}
		}()
		return 0, agentrt.ModelRef{}, ctx.Err()
	}
}

func (d *decidingRuntime) endedWith() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ended
}

func (e *env) decidingRuntime() *decidingRuntime {
	d := &decidingRuntime{Runtime: e.rt, fake: e.rt, entered: make(chan struct{}), answer: make(chan struct{})}
	e.svc.agent = func(context.Context) (Runtime, error) { return d, nil }
	return d
}

func (e *env) attemptStates() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT state FROM continue_attempts ORDER BY created_at`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var states []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		states = append(states, s)
	}
	return states
}

func TestAnArchiveWaitsForTheRuntimesAnswerToAContinueWhoseBrowserLeft(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit, e.svc.admitMargin = 3*time.Second, 20*time.Millisecond
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	d := e.decidingRuntime()

	ctx, leave := context.WithCancel(context.Background())
	continued := owner.sendCancelled(ctx, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	select {
	case <-d.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the continue never reached the runtime")
	}
	leave()
	archived := owner.sendCancelled(context.Background(), http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	select {
	case <-archived:
		t.Fatal("an archive finished while the runtime had not yet decided the continue its browser left")
	case <-time.After(300 * time.Millisecond):
	}

	released := time.Now()
	close(d.answer)
	select {
	case rec := <-archived:
		if rec.Code != http.StatusOK {
			t.Fatalf("the archive answered %d, want 200", rec.Code)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("the archive was still held %v after the runtime answered: the exclusion lasts the whole admission window, not the runtime's answer", time.Since(released))
	}
	<-continued
	if err := d.endedWith(); err != nil {
		t.Fatalf("the call to the runtime ended with %v: the browser leaving must not cancel it", err)
	}
	if got := e.continues(); len(got) != 1 {
		t.Fatalf("the runtime admitted %d continues, want exactly one", len(got))
	}
	if states := e.attemptStates(); len(states) != 1 || states[0] != attemptAdmitted && states[0] != attemptSettled {
		t.Fatalf("attempt states = %v, want the one continue recorded as admitted", states)
	}
}

func TestAContinueWhoseBrowserLeftIsStillBoundedByItsAdmissionTime(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit, e.svc.admitMargin = 200*time.Millisecond, 20*time.Millisecond
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	d := e.decidingRuntime()

	ctx, leave := context.WithCancel(context.Background())
	continued := owner.sendCancelled(ctx, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	<-d.entered
	leave()
	archived := owner.sendCancelled(context.Background(), http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	select {
	case rec := <-archived:
		if rec.Code != http.StatusOK {
			t.Fatalf("the archive answered %d, want 200", rec.Code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a continue the runtime never answered held the archive past its admission time")
	}
	<-continued
	if err := d.endedWith(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the call ended with %v, want the admission deadline", err)
	}
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("a continue nobody answered was admitted: %+v", got)
	}
}

func TestAContinueCancelledBeforeItHoldsTheLockNeverReachesTheRuntime(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit = time.Minute
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	d := e.decidingRuntime()
	unlock, ok := e.svc.lock(context.Background(), c.ID)
	if !ok {
		t.Fatal("the lock of a free conversation was refused")
	}
	ctx, leave := context.WithCancel(context.Background())
	continued := owner.sendCancelled(ctx, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	time.Sleep(100 * time.Millisecond)
	leave()
	select {
	case <-continued:
	case <-time.After(2 * time.Second):
		t.Fatal("a continue whose browser left kept waiting for the lock")
	}
	unlock()
	d.mu.Lock()
	called := d.called
	d.mu.Unlock()
	if called {
		t.Fatal("a continue whose browser left while it waited for the lock reached the runtime")
	}
	if states := e.attemptStates(); len(states) != 0 {
		t.Fatalf("attempt states = %v, want none", states)
	}
}
