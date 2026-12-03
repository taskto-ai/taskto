package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestCloseWaitsForATurnsBackgroundWork(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	reading, release := make(chan struct{}), make(chan struct{})
	e.rt.mu.Lock()
	e.rt.onEntries = func() {
		select {
		case reading <- struct{}{}:
		default:
		}
		<-release
	}
	e.rt.mu.Unlock()
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn's usage was never read")
	}

	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := e.svc.Close(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close returned %v while the turn's work was still running, want %v", err, context.DeadlineExceeded)
	}

	close(release)
	long, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := e.svc.Close(long); err != nil {
		t.Fatalf("Close after the work ended: %v", err)
	}
}

func TestNoBackgroundWorkStartsAfterClose(t *testing.T) {
	e := newEnv(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.svc.Close(ctx); err != nil {
		t.Fatal(err)
	}
	ran := make(chan struct{}, 1)
	e.svc.goBackground(func() { ran <- struct{}{} })
	if err := e.svc.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
		t.Fatal("background work started after Close")
	default:
	}
}
