package conversations

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestSendForOwnerSendsAsTheOwnerOnceAndRefusesEveryoneElse(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	conv := owner.create(ws, nil)
	var submitted atomic.Int32
	e.rt.mu.Lock()
	e.rt.onSubmit = func() { submitted.Add(1) }
	e.rt.mu.Unlock()
	ctx := context.Background()

	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:1", nil); err != nil {
		t.Fatalf("the owner's message: %v", err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:1", nil); err != nil {
		t.Fatalf("the same message again: %v", err)
	}
	var refused *SendFailure
	if err := e.svc.SendForOwner(ctx, other.id, ws, conv.ID, "hello", "node-wait:2", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("another person's send = %v, want a 404", err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws+100, conv.ID, "hello", "node-wait:3", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("a workspace the owner isn't in = %v, want a 404", err)
	}
	if _, err := e.db.Exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, owner.id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:4", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("a disabled owner = %v, want a 404", err)
	}
	if got := submitted.Load(); got < 1 || got > 2 {
		t.Fatalf("%d submissions reached the runtime for one message and its retry", got)
	}
}

func TestSendForOwnerAsksItsGuardRightBeforeTheMessageIsSentAndSendsNothingWhenItRefuses(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	var submitted atomic.Int32
	e.rt.mu.Lock()
	e.rt.onSubmit = func() { submitted.Add(1) }
	e.rt.mu.Unlock()
	stop := errors.New("the wait was canceled")
	var asked atomic.Int32
	err := e.svc.SendForOwner(context.Background(), owner.id, ws, conv.ID, "hello", "node-wait:1", func(context.Context) error {
		asked.Add(1)
		if submitted.Load() != 0 {
			t.Error("the guard ran after the message was sent")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("a refused guard = %v, want its own error", err)
	}
	if asked.Load() != 1 || submitted.Load() != 0 {
		t.Fatalf("the guard was asked %d times and %d messages were sent", asked.Load(), submitted.Load())
	}
}
