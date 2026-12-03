package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestCloseWaitsForATurnsBackgroundWork(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	reading, release := make(chan struct{}, 1), make(chan struct{})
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

func TestBackgroundWorkNeverStartsAfterCloseReturns(t *testing.T) {
	for i := 0; i < 300; i++ {
		svc := New(nil, nil)
		var returned, late atomic.Bool
		stop := make(chan struct{})
		spawned := make(chan struct{})
		go func() {
			defer close(spawned)
			for {
				select {
				case <-stop:
					return
				default:
				}
				svc.goBackground(func() {
					if returned.Load() {
						late.Store(true)
					}
				})
			}
		}()
		time.Sleep(time.Duration(i%5) * 100 * time.Microsecond)
		if err := svc.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		returned.Store(true)
		time.Sleep(200 * time.Microsecond)
		close(stop)
		<-spawned
		if late.Load() {
			t.Fatalf("round %d: background work started after Close returned", i)
		}
		if err := svc.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}
