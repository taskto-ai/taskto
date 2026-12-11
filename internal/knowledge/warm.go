package knowledge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/access"
)

func (s *Store) Warm(ctx context.Context, sp access.Space) (done bool, err error) {
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if _, _, _, _, kept := s.Kept(sp); kept {
		return true, nil
	}
	st, changes, done, err := s.beginWarm(ctx, sp)
	if st == nil {
		return done, err
	}
	u, err := s.measure(ctx, sp)
	if err != nil {
		return true, err
	}
	if s.afterMeasure != nil {
		s.afterMeasure(sp)
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	return s.finishWarm(ctx, st, sp, changes, &u)
}

func (s *Store) beginWarm(ctx context.Context, sp access.Space) (st *spaceState, changes uint64, done bool, err error) {
	st = s.tryRLockSpace(sp)
	if st == nil {
		return nil, 0, false, nil
	}
	defer st.mu.RUnlock()
	if err := s.admit(st, sp); err != nil {
		if errors.Is(err, ErrSpaceRemoved) {
			return nil, 0, true, nil
		}
		return nil, 0, true, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, true, err
	}
	return st, st.changes(), true, nil
}

func (s *Store) finishWarm(ctx context.Context, counted *spaceState, sp access.Space, changes uint64, u *usage) (done bool, err error) {
	st := s.tryRLockSpace(sp)
	if st == nil {
		return false, nil
	}
	defer st.mu.RUnlock()
	if st != counted {
		return true, nil
	}
	if err := s.admit(st, sp); err != nil {
		if errors.Is(err, ErrSpaceRemoved) {
			return true, nil
		}
		return true, err
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	st.publishIfUnchanged(changes, u)
	return true, nil
}

func (s *Store) tryRLockSpace(sp access.Space) *spaceState {
	for {
		st := s.state(sp.ID)
		if !st.mu.TryRLock() {
			return nil
		}
		s.mu.Lock()
		current := s.spaces[sp.ID] == st
		s.mu.Unlock()
		if current {
			return st
		}
		st.mu.RUnlock()
	}
}

type WarmUp struct {
	Spaces     func(ctx context.Context) ([]access.Space, error)
	RetryEvery time.Duration
	Rounds     int
}

func (s *Store) WarmAll(ctx context.Context, w WarmUp) error {
	spaces, err := w.Spaces(ctx)
	if err != nil {
		return fmt.Errorf("knowledge: listing the spaces to count: %w", err)
	}
	for round := 0; len(spaces) > 0; round++ {
		var busy []access.Space
		for _, sp := range spaces {
			done, err := s.Warm(ctx, sp)
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err != nil:
				slog.Warn("knowledge: counting a space's storage at start", "space", sp.ID, "err", err)
			case !done:
				busy = append(busy, sp)
			}
		}
		if len(busy) == 0 || round+1 >= w.Rounds {
			return nil
		}
		spaces = busy
		timer := time.NewTimer(w.RetryEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
