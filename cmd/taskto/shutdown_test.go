package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
)

func TestTheDrainAndThePairedComputersShareOneShutdownDeadline(t *testing.T) {
	oldClose := closeComputers
	release, entered := make(chan struct{}), make(chan struct{})
	closeComputers = func(*nodes.Service) error {
		close(entered)
		<-release
		return nil
	}
	t.Cleanup(func() {
		close(release)
		<-entered
		closeComputers = oldClose
	})

	inflight := drain.New()
	admitted := make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: inflight.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(admitted)
		time.Sleep(600 * time.Millisecond)
	}))}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+ln.Addr().String(), nil)
		if err != nil {
			return
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-admitted

	const grace, wait = 20 * time.Millisecond, time.Second
	started := time.Now()
	serverErr, computersErr := stopServing(inflight, srv, new(nodes.Service), grace, wait)
	took := time.Since(started)
	if serverErr != nil {
		t.Fatalf("the server's requests did not end within the wait: %v", serverErr)
	}
	if !errors.Is(computersErr, drain.ErrBusy) {
		t.Fatalf("a Close that does not return was reported as %v, not busy", computersErr)
	}
	if limit := grace + wait + 250*time.Millisecond; took > limit {
		t.Fatalf("stopping took %s, longer than the one shared deadline of %s plus slack: the computers' wait started again after the drain", took, grace+wait)
	}
}

func TestWithNoPairedComputersTheShutdownTakesNoComputerHelpers(t *testing.T) {
	oldClose := closeComputers
	called := false
	closeComputers = func(*nodes.Service) error { called = true; return nil }
	t.Cleanup(func() { closeComputers = oldClose })
	inflight := drain.New()
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: inflight.Handler(http.NotFoundHandler())}
	serverErr, computersErr := stopServing(inflight, srv, nil, 20*time.Millisecond, time.Second)
	if serverErr != nil || computersErr != nil || called {
		t.Fatalf("with no paired computers: server %v, computers %v, close called %v", serverErr, computersErr, called)
	}
}

func TestWaitingForThePairedComputersIsUntilTheDeadlineAndNoLonger(t *testing.T) {
	done := make(chan error, 1)
	done <- nil
	if err := waitForComputers(done, time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("a Close that had returned was reported as %v after the deadline", err)
	}
	started := time.Now()
	err := waitForComputers(make(chan error), time.Now().Add(100*time.Millisecond))
	if !errors.Is(err, drain.ErrBusy) {
		t.Fatalf("got %v, want busy", err)
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("waited %s for a 100 ms deadline", took)
	}
}

func TestTheCloseHookIsTakenBeforeTheClosingGoroutineStarts(t *testing.T) {
	oldClose := closeComputers
	ran := make(chan struct{})
	closeComputers = func(*nodes.Service) error {
		close(ran)
		return nil
	}
	done := startClosingComputers(new(nodes.Service))
	closeComputers = oldClose
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	default:
		t.Fatal("the goroutine ran the hook that was in place when it started, not the one it was started with")
	}
}
