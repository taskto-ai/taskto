package main

import (
	"context"
	"errors"
	"io"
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

func TestAnOpenTerminalSaysItsLastWordBeforeTheRequestsAreCut(t *testing.T) {
	for name, stuck := range map[string]bool{"terminals that end": false, "terminals that hang": true} {
		t.Run(name, func(t *testing.T) {
			oldTerminals, oldComputers := closeTerminals, closeComputers
			t.Cleanup(func() { closeTerminals, closeComputers = oldTerminals, oldComputers })
			live, said := make(chan struct{}), make(chan bool, 1)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			inflight := drain.New()
			var cut context.Context
			waiting, cutAt := make(chan struct{}), make(chan time.Time, 1)
			srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: inflight.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/slow" {
					close(waiting)
					<-r.Context().Done()
					cutAt <- time.Now()
					return
				}
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.Close() }()
				cut = r.Context()
				close(live)
				<-r.Context().Done()
			}))}
			closeComputers = func(*nodes.Service) error { return nil }
			closeTerminals = func(*nodes.Service) {
				if stuck {
					<-release
					return
				}
				time.Sleep(50 * time.Millisecond)
				said <- cut.Err() == nil
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = srv.Serve(ln) }()
			conn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			<-live
			go func() {
				if resp, err := http.Get("http://" + ln.Addr().String() + "/slow"); err == nil {
					_ = resp.Body.Close()
				}
			}()
			<-waiting
			const grace = 800 * time.Millisecond
			started := time.Now()
			serverErr, computersErr := stopServing(inflight, srv, new(nodes.Service), grace, time.Second)
			if serverErr != nil || computersErr != nil {
				t.Fatal(serverErr, computersErr)
			}
			if took := (<-cutAt).Sub(started); took < grace-50*time.Millisecond || took > grace+200*time.Millisecond {
				t.Fatalf("a request that never ends was cut after %s, want the grace of %s", took, grace)
			}
			if !stuck && !<-said {
				t.Fatal("the page was cut off before its terminal had ended")
			}
		})
	}
}
