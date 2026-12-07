package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/drain"
)

func TestShuttingDownEndsTheHomeSocketItsConnectionsAndTheLoop(t *testing.T) {
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	path := filepath.Join(dir, "home.sock")
	l := startHomeLoop(t, path)
	var half []net.Conn
	for range 3 {
		c, ok := dialsWithin(path, 5*time.Second)
		if !ok {
			t.Fatal("no connection")
		}
		if _, err := c.Write([]byte("TTH")); err != nil {
			t.Fatal(err)
		}
		half = append(half, c)
	}
	l.tracker.Stop()
	if err := l.tracker.Wait(5 * time.Second); err != nil {
		t.Fatalf("the drain: %v", err)
	}
	select {
	case <-l.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop kept running")
	}
	var wg sync.WaitGroup
	for _, c := range half {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("a half-open connection survived the shutdown: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket file stayed: %v", err)
	}
}

func TestStoppingTheServerEndsAHalfOpenHomeConnectionWhileARequestIsStillInItsGrace(t *testing.T) {
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	path := filepath.Join(dir, "home.sock")
	inflight := drain.New()
	svc := pairedService(t)
	old := homeSocketRetry
	homeSocketRetry = 10 * time.Millisecond
	t.Cleanup(func() { homeSocketRetry = old })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	loop := make(chan struct{})
	go func() {
		defer close(loop)
		serveHomeSocket(ctx, path, svc, inflight)
	}()
	half, ok := dialsWithin(path, 5*time.Second)
	if !ok {
		t.Fatal("no connection")
	}
	if _, err := half.Write([]byte("TTH")); err != nil {
		t.Fatal(err)
	}

	admitted, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: inflight.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(admitted)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		if res, err := http.Get("http://" + ln.Addr().String()); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-admitted

	const grace, wait = 30 * time.Second, 30 * time.Second
	stopped := make(chan [2]error, 1)
	go func() {
		serverErr, computersErr := stopServing(inflight, srv, svc, grace, wait)
		stopped <- [2]error{serverErr, computersErr}
	}()
	_ = half.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, readErr := half.Read(make([]byte, 1))
	select {
	case <-stopped:
		t.Fatal("the shutdown was already over, so the request wasn't in its grace")
	default:
	}
	if readErr == nil || errors.Is(readErr, os.ErrDeadlineExceeded) {
		t.Fatalf("the half-open connection stayed open while a request was in its grace: %v", readErr)
	}
	close(release)
	if errs := <-stopped; errs[0] != nil || errs[1] != nil {
		t.Fatalf("stopping: %v %v", errs[0], errs[1])
	}
	select {
	case <-loop:
	case <-time.After(5 * time.Second):
		t.Fatal("the home socket's loop kept running")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket stayed: %v", err)
	}
}
