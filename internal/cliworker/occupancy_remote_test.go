//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func fakeWorker(t *testing.T, h http.Handler) *cliworker.Remote {
	t.Helper()
	dir, err := os.MkdirTemp("", "ow")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "w.sock")
	ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return cliworker.NewRemote(socket)
}

func TestRemoteOccupancyReadsTheWorkersRunningAndQueuedTurns(t *testing.T) {
	h := newHarness(t, func(c *cliworker.Config) { c.MaxTurns, c.MaxTurnsPerUser = 5, 1 })
	h.w.SetGroupWaitForTest(-1)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, TermWriteMS: 200}, true)
	r := serve(t, h)
	ctx := context.Background()

	idle, err := r.Occupancy(ctx)
	if err != nil || idle != (cliworker.Occupancy{MaxTurns: 5, MaxPerUser: 1}) {
		t.Fatalf("idle: %+v %v", idle, err)
	}
	first, _, err := h.w.Start(spec("first", 1, cliworker.Claude, "work"))
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, first, cliworker.EventTool, "")
	queued, _, err := h.w.Start(spec("queued", 1, cliworker.Claude, "more"))
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, queued, cliworker.EventNotice, "waiting for another turn")
	busy, err := r.Occupancy(ctx)
	if err != nil || busy.Running != 1 || busy.Waiting != 1 || busy.BusiestPerson != 1 || busy.MaxTurns != 5 || busy.MaxPerUser != 1 {
		t.Fatalf("busy: %+v %v", busy, err)
	}
	if want := h.w.Occupancy(); busy != want {
		t.Fatalf("the remote read %+v, the worker holds %+v", busy, want)
	}
}

func TestRemoteOccupancyIsAnErrorForAnythingButWholeCounts(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"an error status": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusInternalServerError) },
		"not found":       http.NotFound,
		"not json":        func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"an extra field": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1,"user":"x"}`))
		},
		"a negative count": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":-1,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}`))
		},
		"a fraction": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1.5,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}`))
		},
		"an empty object": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) },
		"null":            func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`null`)) },
		"a null field": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":null,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}`))
		},
		"a missing field": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":3}`)) },
		"trailing garbage": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1} x`))
		},
		"a second object": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}{}`))
		},
		"an exponent": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1e2,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}`))
		},
		"an oversized body": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1,"waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}` + strings.Repeat(" ", 4096)))
		},
		"a string": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":"1","waiting":0,"max_turns":8,"max_per_user":3,"busiest_person":1}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := fakeWorker(t, handler)
			if o, err := r.Occupancy(context.Background()); err == nil {
				t.Fatalf("answered %+v", o)
			}
		})
	}
}

func TestRemoteOccupancyGivesUpOnAWorkerThatDoesNotAnswer(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r := fakeWorker(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	start := time.Now()
	if _, err := r.Occupancy(context.Background()); err == nil {
		t.Fatal("a worker that never answered gave a figure")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
}

func TestRemoteOccupancyOfAWorkerThatIsGoneIsUnreachable(t *testing.T) {
	r := cliworker.NewRemote(filepath.Join(t.TempDir(), "none.sock"))
	if _, err := r.Occupancy(context.Background()); !errors.Is(err, cliworker.ErrUnreachable) {
		t.Fatalf("%v", err)
	}
}
