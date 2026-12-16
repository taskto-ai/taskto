package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/cliworker"
)

type limitTurn struct {
	key watchKey
	at  pin
	seq int
}

func (s *Service) trackLimits(id string, key watchKey, at pin) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limitTurns == nil {
		s.limitTurns = make(map[string]limitTurn)
	}
	s.limitTurns[id] = limitTurn{key: key, at: at, seq: -1}
}

func (s *Service) invalidateLimits(key watchKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, turn := range s.limitTurns {
		if turn.key == key {
			delete(s.limitTurns, id)
		}
	}
}

func (s *Service) recordTurnLimits(ctx context.Context, id string, at pin, e cliworker.Event) error {
	s.mu.Lock()
	turn, ok := s.limitTurns[id]
	s.mu.Unlock()
	if !ok || turn.at != at {
		return nil
	}
	unlock := s.lockAccount(turn.key)
	defer unlock()
	s.mu.Lock()
	current, ok := s.limitTurns[id]
	if !ok || current.at != at || current.seq >= e.Seq {
		s.mu.Unlock()
		return nil
	}
	current.seq = e.Seq
	s.limitTurns[id] = current
	s.mu.Unlock()
	return s.recordLimits(ctx, at, e.Limits)
}
