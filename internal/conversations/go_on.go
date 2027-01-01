package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

type GoOn struct {
	Ref
	Model agentrt.ModelRef
	Turn  string
	Ended int64
	Wait  int
	Fresh bool
	Guard func(ctx context.Context, tx *sql.Tx, attempt string) error
}

type Sending int

const (
	SendingLost Sending = iota
	SendingUnsettled
	SendingRefused
)

func GoingOn(ctx context.Context, tx *sql.Tx, conversation int64, attempt string) (Sending, error) {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM continue_attempts WHERE id = ? AND conversation_id = ?`, attempt, conversation).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return SendingLost, nil
	}
	switch state {
	case attemptPending:
		return SendingUnsettled, err
	case attemptRefused:
		return SendingRefused, err
	}
	return SendingLost, err
}

func (s *Service) GoOn(ctx context.Context, g GoOn) error {
	if s.agent == nil {
		return ErrRuntimeDown
	}
	release, err := s.gate.Use(ctx, g.Conversation)
	if err != nil {
		return err
	}
	defer release()
	done, err := s.holdModel(ctx, g.Conversation)
	if err != nil {
		return err
	}
	defer done()
	unlock, ok := s.lock(ctx, g.Conversation)
	if !ok {
		return ctx.Err()
	}
	defer unlock()
	p, err := PrivatePrincipalOf(ctx, s.db, g.Conversation)
	if err == nil && (p.User != g.User || p.Workspace != g.Workspace) {
		return ErrInactive
	}
	if err != nil {
		return err
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	current, err := rt.Model(ctx, p.AgentConversation)
	if err != nil {
		return err
	}
	if current.ModelRef != g.Model {
		return ErrInactive
	}
	entry, err := lastReply(ctx, rt, p.AgentConversation)
	if err != nil {
		return err
	}
	if entry == 0 {
		return ErrInactive
	}
	effort, err := s.effortNow(ctx, g.Conversation)
	if err != nil {
		return err
	}
	tools, err := s.continueTools(ctx, p, g.Model.Provider)
	if err != nil {
		return err
	}
	by := time.Now().Add(s.admitLimit)
	ctx, cancel := context.WithDeadline(ctx, by)
	defer cancel()
	a, err := s.beginAttempt(ctx, p, g.Model, entry, current.Revision, by, func(tx *sql.Tx, id string) error {
		if err := g.Guard(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE continue_attempts SET wait_count = ?, wait_account = '' WHERE id = ?`, g.Wait, id)
		return err
	})
	if err != nil {
		return err
	}
	sub, _, err := rt.Continue(ctx, p.AgentConversation, a.id, current.Revision, g.Model, entry, agentrt.WithEffort(effort), tools, func(b *agentrt.ContinueBody) {
		b.Automatic, b.Unattended, b.LimitTurn, b.EndedSubmission = g.Ended == 0, true, g.Turn, g.Ended
		b.LimitFresh = g.Fresh
	})
	if err != nil {
		cause := err
		if sub, err = s.continueOutcome(ctx, rt, a, cause); err != nil {
			var refused *agentrt.StatusError
			if errors.As(cause, &refused) && refused.Code == http.StatusConflict && refused.Reason != "busy" {
				return ErrInactive
			}
			return err
		}
	}
	s.admitAttempt(context.WithoutCancel(ctx), rt, a, sub)
	return nil
}

func (s *Service) RecordGoneOn(ctx context.Context, conversation int64, attempt string, submission int64) error {
	a, found, err := s.loadAttempt(ctx, attempt)
	if err != nil || !found || a.principal.Conversation != conversation || a.state != attemptPending {
		return err
	}
	_, err = s.transition(ctx, a, attemptPending, attemptAdmitted, submission, true)
	return err
}
