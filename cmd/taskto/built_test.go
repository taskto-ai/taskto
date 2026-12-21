//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var builtTaskto struct {
	once sync.Once
	dir  string
	bin  string
	err  error
}

func taskToBinary(t *testing.T) string {
	t.Helper()
	builtTaskto.once.Do(func() {
		dir, err := os.MkdirTemp("", "taskto-bin-")
		if err != nil {
			builtTaskto.err = err
			return
		}
		builtTaskto.dir = dir
		bin := filepath.Join(dir, "taskto")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
			builtTaskto.err = &buildError{err: err, out: string(out)}
			return
		}
		builtTaskto.bin = bin
	})
	if builtTaskto.err != nil {
		t.Fatalf("go build: %v", builtTaskto.err)
	}
	return builtTaskto.bin
}

type buildError struct {
	err error
	out string
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.out }

func removeBuiltTaskto() {
	if builtTaskto.dir != "" {
		_ = os.RemoveAll(builtTaskto.dir)
	}
}
