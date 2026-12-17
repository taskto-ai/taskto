package nodes

import (
	"sync"
	"testing"
)

func TestOnWindowsTheSystemIsRequiredWhileHeldAndOnlyContinuousAfter(t *testing.T) {
	var mu sync.Mutex
	var states []uintptr
	old := awakeState
	awakeState = func(state uintptr) {
		mu.Lock()
		states = append(states, state)
		mu.Unlock()
	}
	t.Cleanup(func() { awakeState = old })
	a := newAwakeWith(true, startAwake, nil)
	release := a.Hold()
	mu.Lock()
	held := append([]uintptr(nil), states...)
	mu.Unlock()
	if len(held) != 1 || held[0] != esContinuous|esSystemRequired {
		t.Fatalf("while held: %#x", held)
	}
	release()
	mu.Lock()
	defer mu.Unlock()
	if len(states) != 2 || states[1] != esContinuous {
		t.Fatalf("after the last turn: %#x", states)
	}
}
