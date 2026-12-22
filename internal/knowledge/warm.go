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
	if err := s.rowExists(ctx, sp); err != nil {
		return true, ignoreRemoved(err)
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	st, changes, done := s.beginWarm(sp)
	if st == nil {
		return done, nil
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
	if err := s.rowExists(ctx, sp); err != nil {
		return true, ignoreRemoved(err)
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	return s.finishWarm(st, sp, changes, &u), nil
}

func ignoreRemoved(err error) error {
	if errors.Is(err, ErrSpaceRemoved) {
		return nil
	}
	return err
}

func (s *Store) beginWarm(sp access.Space) (st *spaceState, changes uint64, done bool) {
	st = s.tryLockSpace(sp, false)
	if st == nil {
		return nil, 0, false
	}
	defer st.mu.RUnlock()
	if st.refuses(sp) != nil {
		return nil, 0, true
	}
	if _, kept := st.kept(); kept {
		return nil, 0, true
	}
	st.serve(sp.Generation)
	return st, st.changes(), true
}

func (s *Store) finishWarm(counted *spaceState, sp access.Space, changes uint64, u *usage) (done bool) {
	st := s.tryLockSpace(sp, true)
	if st == nil {
		return false
	}
	defer st.mu.Unlock()
	if st != counted || st.refuses(sp) != nil {
		return true
	}
	if st.publishIfUnchanged(changes, u) {
		return true
	}
	_, kept := st.kept()
	return kept
}

func (s *Store) tryLockSpace(sp access.Space, write bool) *spaceState {
	for {
		st := s.state(sp.ID)
		if write {
			if !st.mu.TryLock() {
				return nil
			}
		} else if !st.mu.TryRLock() {
			return nil
		}
		s.mu.Lock()
		current := s.spaces[sp.ID] == st
		s.mu.Unlock()
		if current {
			return st
		}
		if write {
			st.mu.Unlock()
		} else {
			st.mu.RUnlock()
		}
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
