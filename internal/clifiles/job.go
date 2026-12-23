package clifiles

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

const (
	CleanupKind  schedule.Kind = "cli.files.cleanup"
	cleanupEvery               = 24 * time.Hour
	defaultIdle                = 7 * 24 * time.Hour
)

type cleanupPayload struct {
	Conversation int64 `json:"conversation"`
}

func (s *Service) Attach(sch *schedule.Service) error {
	s.o.Scheduler = sch
	return sch.RegisterServer(CleanupKind, s.cleanup)
}

func (s *Service) arm(ctx context.Context, t Turn) {
	if s.o.Scheduler == nil {
		return
	}
	payload, err := json.Marshal(cleanupPayload{Conversation: t.Conversation})
	if err == nil {
		_, err = s.o.Scheduler.Schedule(ctx, s.o.DB, schedule.Job{
			Kind: CleanupKind, UserID: t.User, WorkspaceID: t.Workspace, DedupeKey: strconv.FormatInt(t.Conversation, 10),
			Payload: payload, RunAt: s.o.Scheduler.Now().Add(cleanupEvery), Every: cleanupEvery,
		})
	}
	if err != nil {
		slog.WarnContext(ctx, "cli files: the cleanup of a working folder was not scheduled", "conversation", t.Conversation, "err", err)
	}
}

func (s *Service) disarm(ctx context.Context, t Turn) {
	if s.o.Scheduler == nil {
		return
	}
	if _, err := s.o.Scheduler.Cancel(ctx, s.o.DB, t.User, CleanupKind, strconv.FormatInt(t.Conversation, 10)); err != nil {
		slog.WarnContext(ctx, "cli files: the cleanup of a working folder was not cancelled", "conversation", t.Conversation, "err", err)
	}
}

func (s *Service) cleanup(ctx context.Context, job schedule.Job) error {
	var p cleanupPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.Conversation <= 0 {
		return schedule.Permanent(errors.New("the cleanup job names no conversation"))
	}
	u, ok, err := s.use(ctx, p.Conversation)
	if err != nil {
		return err
	}
	if !ok {
		s.disarm(ctx, Turn{Conversation: p.Conversation, User: job.UserID})
		return nil
	}
	idle := s.o.Idle
	if u.archived {
		idle = min(idle, cleanupEvery)
	}
	if s.o.Now().Sub(u.last) < idle {
		return nil
	}
	s.ReleaseAsync(p.Conversation)
	return nil
}

func (s *Service) ReleaseAsync(conversation int64) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), s.releaseTimeout())
		defer cancel()
		if err := s.Release(ctx, conversation, true); err != nil {
			slog.Warn("cli files: a working folder could not be released; the cleanup tries again", "conversation", conversation, "err", err)
		}
	}()
}

func (s *Service) Close() { s.wg.Wait() }
