package nodes

import (
	"sync"
	"testing"
	"time"
)

func TestAnExitReportedLateByAnEarlierInhibitorNeverTouchesALaterOne(t *testing.T) {
	var mu sync.Mutex
	var exits []func(time.Duration)
	starts, stops := 0, 0
	a := newAwakeWith(true, func(exited func(time.Duration)) (func(), error) {
		mu.Lock()
		defer mu.Unlock()
		starts++
		exits = append(exits, exited)
		return func() {
			mu.Lock()
			stops++
			mu.Unlock()
		}, nil
	}, nil)
	a.Hold()()
	release := a.Hold()
	mu.Lock()
	late := exits[0]
	mu.Unlock()
	late(5 * time.Second)
	mu.Lock()
	if starts != 2 {
		t.Fatalf("a late exit of the first helper started %d helpers", starts)
	}
	mu.Unlock()
	release()
	mu.Lock()
	defer mu.Unlock()
	if stops != 2 {
		t.Fatalf("%d helpers were stopped, want both", stops)
	}
}
