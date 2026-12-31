package budgets

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/instancelimits"
)

func TestOnlyALimitWaitsForTheCount(t *testing.T) {
	slots := instancelimits.NewCounter(instancelimits.Turns)
	gate := LimitTurnsAfter(make(chan struct{}), nil, slots)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := gate.Reserve(ctx, Turn{}); err != nil || slots.Held() != 1 {
		t.Fatalf("with no limit = %v, %d held", err, slots.Held())
	}
	slots.SetLimit(5)
	if _, err := gate.Reserve(ctx, Turn{}); !errors.Is(err, context.DeadlineExceeded) || slots.Held() != 1 {
		t.Fatalf("with a limit = %v, %d held", err, slots.Held())
	}
	if _, err := gate.Reserve(t.Context(), Turn{Continuation: true}); err != nil {
		t.Fatalf("a turn that goes on = %v", err)
	}
}
