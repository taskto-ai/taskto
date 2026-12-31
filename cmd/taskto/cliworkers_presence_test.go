//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
)

func TestEveryModeAsksAtTheWorkersSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "worker")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, mode := range []string{"off", "container", "local-unsafe"} {
		cfg := config.Default()
		cfg.DataDir = t.TempDir()
		cfg.CLIWorkers = mode
		cfg.CLIWorkerSocket = filepath.Join(dir, "worker.sock")
		svc, stop, err := startCLIWorkers(context.Background(), cfg, cliWorkersDB(t), testKey(t))
		if err != nil {
			t.Fatalf("%q: %v", mode, err)
		}
		if got := svc.WorkerPresence(context.Background()); got != cliworker.PresenceAway {
			t.Errorf("%q: a worker whose socket is gone is %q", mode, got)
		}
		if err := stop(); err != nil {
			t.Errorf("%q: stop: %v", mode, err)
		}
	}
}
