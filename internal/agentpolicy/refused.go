package agentpolicy

import (
	"context"
	"log/slog"
)

type Recorder interface {
	Denial(ctx context.Context, workspace, user int64, rule Reason) error
}

type Refuser interface {
	Refused(ctx context.Context, workspace, user int64, reason Reason)
}

func (s *Service) WithRecorder(r Recorder) *Service {
	s.recorder = r
	return s
}

func (s *Service) Refused(ctx context.Context, workspace, user int64, reason Reason) {
	if s.recorder == nil || workspace < 1 || user < 1 {
		return
	}
	if err := s.recorder.Denial(context.WithoutCancel(ctx), workspace, user, reason); err != nil {
		slog.WarnContext(ctx, "agent policy: recording a denial failed", "rule", string(reason), "err", err)
	}
}

func Refused(ctx context.Context, a any, workspace, user int64, reason Reason) {
	if r, ok := a.(Refuser); ok {
		r.Refused(ctx, workspace, user, reason)
	}
}
