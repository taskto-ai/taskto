package budgets

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/instancelimits"
)

type turnLimited struct {
	inner Gate
	turns *instancelimits.Counter
	ready <-chan struct{}
}

func LimitTurns(inner Gate, turns *instancelimits.Counter) Gate {
	return &turnLimited{inner: inner, turns: turns}
}

func LimitTurnsAfter(ready <-chan struct{}, inner Gate, turns *instancelimits.Counter) Gate {
	return &turnLimited{inner: inner, turns: turns, ready: ready}
}

func (g *turnLimited) counted(ctx context.Context) error {
	if g.ready == nil || g.turns.Limit() == 0 {
		return nil
	}
	select {
	case <-g.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *turnLimited) Reserve(ctx context.Context, t Turn) (*Reservation, error) {
	var release func()
	if t.Continuation {
		release = g.turns.Force()
	} else {
		if err := g.counted(ctx); err != nil {
			return nil, err
		}
		var err error
		if release, err = g.turns.Acquire(); err != nil {
			return nil, err
		}
	}
	var held *Reservation
	if g.inner != nil {
		var err error
		if held, err = g.inner.Reserve(ctx, t); err != nil {
			release()
			return nil, err
		}
	}
	expire := time.AfterFunc(ReservationTTL, release)
	return held.WithSlot(func() {
		expire.Stop()
		release()
	}), nil
}
