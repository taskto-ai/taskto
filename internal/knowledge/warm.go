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
	st := s.tryLockSpace(sp)
	if st == nil {
		return false, nil
	}
	defer st.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if _, kept := st.kept(); kept {
		return true, nil
	}
	if err := s.admit(st, sp); err != nil {
		if errors.Is(err, ErrSpaceRemoved) {
			return true, nil
		}
		return true, err
	}
	r, err := openRepo(s.dataDir, sp, st, false)
	if err != nil {
		return true, err
	}
	if r == nil {
		u, err := s.measure(sp)
		if err != nil {
			return true, err
		}
		st.publish(&u)
		return true, nil
	}
	defer r.close()
	s.publishUsage(r)
	return true, nil
}

func (s *Store) tryLockSpace(sp access.Space) *spaceState {
	for {
		st := s.state(sp.ID)
		if !st.mu.TryLock() {
			return nil
		}
		s.mu.Lock()
		current := s.spaces[sp.ID] == st
		s.mu.Unlock()
		if current {
			return st
		}
		st.mu.Unlock()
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
