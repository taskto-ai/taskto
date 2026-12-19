//go:build unix

package cliworker_test

import (
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestANodeHoldsTheComputerOnlyWhileATurnRuns(t *testing.T) {
	var held, taken, released atomic.Int32
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Hold = func() func() {
			held.Add(1)
			taken.Add(1)
			return func() {
				released.Add(1)
				held.Add(-1)
			}
		}
	})
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 800})
	if held.Load() != 0 {
		t.Fatal("the computer was held with no turn")
	}
	turn := h.start(t, nspec("hold-turn", 1, cliworker.Claude, "hi"))
	deadline := time.Now().Add(10 * time.Second)
	for held.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("a running turn did not hold the computer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	waitDone(t, turn, 30*time.Second)
	deadline = time.Now().Add(10 * time.Second)
	for held.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the hold outlived the turn")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if taken.Load() != 1 || released.Load() != 1 {
		t.Fatalf("taken %d, released %d", taken.Load(), released.Load())
	}
}
