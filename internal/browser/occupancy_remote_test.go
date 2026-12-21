//go:build unix

package browser

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeBrowserWorker(t *testing.T, h http.HandlerFunc) *Remote {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /browser/occupancy", h)
	return serveRemoteHandler(t, mux)
}

func TestRemoteOccupancyReadsTheWorkersBrowsers(t *testing.T) {
	m := NewManager(Config{Host: newProfileHost(t), Max: 3})
	t.Cleanup(m.Close)
	c := serveRemote(t, m)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	running, limit, err := c.Occupancy(ctx)
	if err != nil || running != 0 || limit != 3 {
		t.Fatalf("idle: %d of %d, %v", running, limit, err)
	}
	startAll(t, m, 1)
	running, limit, err = c.Occupancy(ctx)
	if wantRunning, wantLimit := m.Occupancy(); err != nil || running != wantRunning || limit != wantLimit || running == 0 {
		t.Fatalf("busy: %d of %d, %v; the manager holds %d of %d", running, limit, err, wantRunning, wantLimit)
	}
}

func TestRemoteOccupancyIsAnErrorForAnythingButWholeCounts(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"an error status":  func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusInternalServerError) },
		"not json":         func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"an extra field":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":1,"max":4,"user":7}`)) },
		"a negative":       func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":-1,"max":4}`)) },
		"an empty object":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) },
		"null":             func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`null`)) },
		"a null field":     func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":null,"max":4}`)) },
		"a missing field":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":3}`)) },
		"trailing garbage": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":1,"max":4} x`)) },
		"a second object":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":1,"max":4}{}`)) },
		"an exponent":      func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":1e2,"max":4}`)) },
		"an oversized body": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"running":1,"max":4}` + strings.Repeat(" ", 4096)))
		},
		"a fraction": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"running":1,"max":4.5}`)) },
	} {
		t.Run(name, func(t *testing.T) {
			c := fakeBrowserWorker(t, h)
			if running, limit, err := c.Occupancy(context.Background()); err == nil {
				t.Fatalf("answered %d of %d", running, limit)
			}
		})
	}
}

func TestRemoteOccupancyGivesUpOnAWorkerThatDoesNotAnswer(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c := fakeBrowserWorker(t, func(http.ResponseWriter, *http.Request) { <-release })
	start := time.Now()
	if _, _, err := c.Occupancy(context.Background()); err == nil {
		t.Fatal("a worker that never answered gave a figure")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
}

func TestRemoteOccupancyOfAWorkerThatIsGoneIsUnreachable(t *testing.T) {
	c := NewRemote(filepath.Join(t.TempDir(), "none.sock"))
	if _, _, err := c.Occupancy(context.Background()); err == nil {
		t.Fatal("a missing worker gave a figure")
	}
}
