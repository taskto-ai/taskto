//go:build !windows

package speech

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTheRuntimeIsKilledWithItsChildrenAtTheCallersBound(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	bound, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	begun := time.Now()
	_, err := l.e.Speak(bound, "sleep", Options{Language: "en"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > 8*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(begun))
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(l.read("child.pid")))
	if perr != nil {
		t.Fatal(perr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the runtime's child %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
