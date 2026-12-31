package cliaccounts

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/unattended"
)

type askWaiter interface {
	AskWait(ctx context.Context) (cliworker.AskWait, error)
}

var errWaitUnknown = errors.New("the CLI worker doesn't know the routine's turn, so whether it waits is not known")

func (s *Service) RoutineWait(ctx context.Context, user int64, turn string) (cliworker.AskWait, error) {
	if s.worker == nil {
		return cliworker.AskWait{}, errWaitUnknown
	}
	t, found, err := s.worker.FindTurn(user, turn)
	if err != nil {
		return cliworker.AskWait{}, err
	}
	w, asks := t.(askWaiter)
	if !found || !asks {
		return cliworker.AskWait{}, errWaitUnknown
	}
	return w.AskWait(ctx)
}

type answerWaits interface {
	FollowWait(ctx context.Context, w unattended.Work) error
}

func (s *Service) waitsForAnswers(w unattended.Work) bool {
	_, waits := s.kindOf(w.Kind).(answerWaits)
	return waits
}

func (s *Service) followWait(ctx context.Context, w unattended.Work) error {
	if kind, waits := s.kindOf(w.Kind).(answerWaits); waits {
		return kind.FollowWait(ctx, w)
	}
	return nil
}
