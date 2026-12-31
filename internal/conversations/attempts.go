package conversations

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/schedule"
)

const (
	KindSettleContinue schedule.Kind = "conversation.continue"
	KindExpireAttempt  schedule.Kind = "conversation.expire"
)

const (
	attemptPending  = "pending"
	attemptAdmitted = "admitted"
	attemptSettled  = "settled"
	attemptRefused  = "refused"
	attemptLost     = "lost"
)

const (
	attemptEvery     = time.Minute
	attemptMaxAge    = 2 * time.Hour
	attemptRetention = time.Hour
	attemptWaitSlice = 30 * time.Second
)

type attempt struct {
	id         string
	principal  Principal
	model      agentrt.ModelRef
	admitBy    time.Time
	createdAt  time.Time
	endedAt    time.Time
	state      string
	submission int64
	held       claim

	reservation *budgets.Reservation
}

type claim func(ctx context.Context, tx *sql.Tx) error

func stillHeld(ctx context.Context, tx *sql.Tx, held claim) error {
	if held == nil {
		return nil
	}
	return held(ctx, tx)
}

func claimEnded(err error) bool {
	return errors.Is(err, schedule.ErrClaimLost) || errors.Is(err, schedule.ErrOwnerDisabled) || errors.Is(err, schedule.ErrAccessLost)
}

func dropLost(err error) error {
	if errors.Is(err, schedule.ErrClaimLost) {
		return nil
	}
	return err
}

func newAttemptID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (s *Service) now() time.Time {
	if s.sched != nil {
		return s.sched.Now()
	}
	return time.Now()
}

func (s *Service) EnableSettling(sch *schedule.Service) error {
	if err := sch.Register(KindSettleContinue, s.settleJob); err != nil {
		return err
	}
	if err := sch.RegisterServer(KindExpireAttempt, s.expireJob); err != nil {
		return err
	}
	if err := sch.Register(KindLimitWait, s.wakeLimit); err != nil {
		return err
	}
	if err := sch.Register(KindReminder, s.remind); err != nil {
		return err
	}
	s.sched = sch
	return nil
}

func (s *Service) beginAttempt(ctx context.Context, p Principal, model agentrt.ModelRef, afterEntry, revision int64, admitBy time.Time, checks ...func(*sql.Tx, string) error) (attempt, error) {
	a := attempt{id: newAttemptID(), principal: p, model: model, admitBy: admitBy, createdAt: s.now(), state: attemptPending}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return attempt{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM continue_attempts WHERE ended_at < ?`, a.createdAt.Add(-attemptRetention).UnixMilli()); err != nil {
		return attempt{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM continue_attempts WHERE ended_at IS NULL AND created_at < ? AND NOT EXISTS (
			SELECT 1 FROM scheduled_jobs WHERE kind = ? AND dedupe_key = continue_attempts.id AND state IN ('pending', 'running'))`,
		a.createdAt.Add(-attemptMaxAge-attemptRetention).UnixMilli(), string(KindSettleContinue)); err != nil {
		return attempt{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO continue_attempts (id, conversation_id, after_entry, expect_revision, provider, model_id, admit_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.id, p.Conversation, afterEntry, revision, model.Provider, model.ModelID, admitBy.UnixMilli(), a.createdAt.UnixMilli()); err != nil {
		return attempt{}, err
	}
	for _, check := range checks {
		if err := check(tx, a.id); err != nil {
			return attempt{}, err
		}
	}
	if s.sched != nil {
		job := schedule.Job{Kind: KindSettleContinue, UserID: p.User, WorkspaceID: p.Workspace, DedupeKey: a.id, RunAt: admitBy.Add(s.admitMargin), Every: attemptEvery}
		if _, err := s.sched.Schedule(ctx, tx, job); err != nil {
			return attempt{}, err
		}
	}
	return a, tx.Commit()
}

func (s *Service) loadAttempt(ctx context.Context, id string) (attempt, bool, error) {
	var a attempt
	var admitBy, createdAt int64
	var submission, endedAt sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT a.id, a.conversation_id, c.agent_id, c.workspace_id, c.owner_id, a.provider, a.model_id, a.admit_by, a.created_at, a.ended_at, a.state, a.submission_id
		FROM continue_attempts a JOIN conversations c ON c.id = a.conversation_id WHERE a.id = ? AND c.trashed_at IS NULL`, id).
		Scan(&a.id, &a.principal.Conversation, &a.principal.AgentConversation, &a.principal.Workspace, &a.principal.User,
			&a.model.Provider, &a.model.ModelID, &admitBy, &createdAt, &endedAt, &a.state, &submission)
	if errors.Is(err, sql.ErrNoRows) {
		return attempt{}, false, nil
	}
	a.admitBy, a.createdAt, a.submission = time.UnixMilli(admitBy), time.UnixMilli(createdAt), submission.Int64
	if endedAt.Valid {
		a.endedAt = time.UnixMilli(endedAt.Int64)
	}
	return a, err == nil, err
}

func terminal(state string) bool {
	return state == attemptSettled || state == attemptRefused || state == attemptLost
}

func (s *Service) transition(ctx context.Context, a attempt, from, to string, submission int64, touch bool) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillHeld(ctx, tx, a.held); err != nil {
		return false, err
	}
	ended := s.now()
	var endedAt any
	if terminal(to) {
		endedAt = ended.UnixMilli()
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE continue_attempts SET state = ?, submission_id = COALESCE(NULLIF(?, 0), submission_id), ended_at = ? WHERE id = ? AND state = ?`,
		to, submission, endedAt, a.id, from)
	if err != nil {
		return false, err
	}
	moved, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if moved > 0 && touch {
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), has_messages = 1, completed = CASE WHEN ? THEN 0 ELSE completed END WHERE id = ? AND agent_id = ?`,
			to == attemptAdmitted, a.principal.Conversation, a.principal.AgentConversation); err != nil {
			return false, err
		}
	}
	if moved > 0 && terminal(to) {
		if err := s.retire(ctx, tx, a, ended); err != nil {
			return false, err
		}
	}
	return moved > 0, tx.Commit()
}

func (s *Service) retire(ctx context.Context, tx *sql.Tx, a attempt, ended time.Time) error {
	if s.sched == nil {
		return nil
	}
	if _, err := s.sched.Cancel(ctx, tx, a.principal.User, KindSettleContinue, a.id); err != nil {
		return err
	}
	return s.scheduleExpiry(ctx, tx, a, ended)
}

func (s *Service) scheduleExpiry(ctx context.Context, tx *sql.Tx, a attempt, ended time.Time) error {
	job := schedule.Job{Kind: KindExpireAttempt, UserID: a.principal.User, WorkspaceID: a.principal.Workspace, DedupeKey: a.id, RunAt: ended.Add(attemptRetention)}
	_, err := s.sched.Schedule(ctx, tx, job)
	if errors.Is(err, schedule.ErrTooMany) {
		slog.Warn("conversations: too many attempts wait to expire; the next continue removes this one", "conversation", a.principal.Conversation)
		return nil
	}
	return err
}

func (s *Service) lose(ctx context.Context, a attempt) error {
	slog.Warn("conversations: giving up on a continue that could not be settled", "conversation", a.principal.Conversation, "state", a.state)
	for _, from := range []string{attemptPending, attemptAdmitted} {
		if _, err := s.transition(ctx, a, from, attemptLost, 0, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) settle(ctx context.Context, rt Runtime, a attempt) error {
	defer a.reservation.EndTurn()
	if _, err := rt.Wait(ctx, a.submission); err != nil {
		return err
	}
	if err := s.recordAgentUsageHeld(ctx, rt, a.principal, a.model.Provider, a.held); err != nil {
		if claimEnded(err) {
			return err
		}
		slog.Warn("conversations: recording the usage of a continued reply", "conversation", a.principal.Conversation, "err", err)
	} else {
		a.reservation.Release(context.Background())
	}
	_, err := s.transition(ctx, a, attemptAdmitted, attemptSettled, 0, true)
	return err
}

func (s *Service) settleInBackground(rt Runtime, a attempt) {
	s.goBackground(func() {
		ctx, cancel := context.WithTimeout(s.closing, settleWait)
		defer cancel()
		if err := s.settle(ctx, rt, a); err != nil && s.closing.Err() == nil {
			slog.Warn("conversations: settling a continued reply", "conversation", a.principal.Conversation, "err", err)
		}
	})
}

func (s *Service) admittedAs(ctx context.Context, rt Runtime, a attempt) (int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.putBackLimit)
	defer cancel()
	admission, found, err := rt.Attempt(ctx, a.principal.AgentConversation, a.id)
	return admission.SubmissionID, found, err
}

func (s *Service) admitAttempt(ctx context.Context, rt Runtime, a attempt, submission int64) {
	if _, err := s.transition(ctx, a, attemptPending, attemptAdmitted, submission, true); err != nil {
		slog.Warn("conversations: recording that a continue was admitted", "conversation", a.principal.Conversation, "err", err)
	}
	a.state, a.submission = attemptAdmitted, submission
	s.settleInBackground(rt, a)
}

func (s *Service) continueOutcome(ctx context.Context, rt Runtime, a attempt, cause error) (int64, error) {
	ctx = context.WithoutCancel(ctx)
	if definitelyRefused(cause) {
		s.refuse(ctx, a)
		return 0, cause
	}
	unclear := errors.New("the outcome of the continue is unknown: " + cause.Error())
	if !s.waitOutAdmission(a.admitBy) {
		return 0, unclear
	}
	submission, found, err := s.admittedAs(ctx, rt, a)
	switch {
	case err != nil:
		return 0, unclear
	case !found:
		s.refuse(ctx, a)
		return 0, unclear
	}
	return submission, nil
}

func (s *Service) refuse(ctx context.Context, a attempt) {
	if _, err := s.transition(ctx, a, attemptPending, attemptRefused, 0, false); err != nil {
		slog.Warn("conversations: recording that a continue was refused", "conversation", a.principal.Conversation, "err", err)
	}
}

func (s *Service) underClaim(ctx context.Context, job schedule.Job, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.sched.Claim(ctx, tx, job); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) settleJob(ctx context.Context, job schedule.Job) error {
	return dropLost(s.settleHeld(ctx, job))
}

func (s *Service) settleHeld(ctx context.Context, job schedule.Job) error {
	a, found, err := s.loadAttempt(ctx, job.DedupeKey)
	if err != nil {
		return err
	}
	if !found || a.principal.User != job.UserID {
		return s.underClaim(ctx, job, func(tx *sql.Tx) error { return s.cancelJob(ctx, tx, job) })
	}
	if terminal(a.state) {
		return s.underClaim(ctx, job, func(tx *sql.Tx) error { return s.handOver(ctx, tx, job, a) })
	}
	a.held = func(ctx context.Context, tx *sql.Tx) error { return s.sched.Claim(ctx, tx, job) }
	now := s.sched.Now()
	if now.Sub(a.createdAt) > attemptMaxAge {
		return s.lose(ctx, a)
	}
	if a.state == attemptPending && now.Before(a.admitBy.Add(s.admitMargin)) {
		return nil
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return nil
	}
	if a.state == attemptPending {
		submission, found, err := s.admittedAs(ctx, rt, a)
		switch {
		case err != nil:
			slog.Warn("conversations: reading a continue's attempt", "conversation", a.principal.Conversation, "err", err)
			return nil
		case !found:
			_, err := s.transition(ctx, a, attemptPending, attemptRefused, 0, false)
			return err
		}
		if _, err := s.transition(ctx, a, attemptPending, attemptAdmitted, submission, true); err != nil {
			return err
		}
		a.submission = submission
	}
	wait, cancel := context.WithTimeout(ctx, attemptWaitSlice)
	defer cancel()
	if err := s.settle(wait, rt, a); err != nil {
		if claimEnded(err) {
			return err
		}
		if wait.Err() == nil {
			slog.Warn("conversations: settling a continued reply", "conversation", a.principal.Conversation, "err", err)
		}
	}
	return nil
}

func (s *Service) cancelJob(ctx context.Context, tx *sql.Tx, job schedule.Job) error {
	_, err := s.sched.Cancel(ctx, tx, job.UserID, job.Kind, job.DedupeKey)
	return err
}

func (s *Service) handOver(ctx context.Context, tx *sql.Tx, job schedule.Job, a attempt) error {
	if !a.endedAt.Add(attemptRetention).After(s.now()) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM continue_attempts WHERE id = ?`, a.id); err != nil {
			return err
		}
	} else if err := s.scheduleExpiry(ctx, tx, a, a.endedAt); err != nil {
		return err
	}
	return s.cancelJob(ctx, tx, job)
}

func (s *Service) expireJob(ctx context.Context, job schedule.Job) error {
	return dropLost(s.underClaim(ctx, job, func(tx *sql.Tx) error { return s.expire(ctx, tx, job) }))
}

func (s *Service) expire(ctx context.Context, tx *sql.Tx, job schedule.Job) error {
	var endedAt sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT a.ended_at FROM continue_attempts a JOIN conversations c ON c.id = a.conversation_id
		WHERE a.id = ? AND c.owner_id = ?`, job.DedupeKey, job.UserID).Scan(&endedAt)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !endedAt.Valid {
		return s.cancelJob(ctx, tx, job)
	}
	if err != nil {
		return err
	}
	due := time.UnixMilli(endedAt.Int64).Add(attemptRetention)
	if due.After(s.now()) {
		job.RunAt = due
		_, err := s.sched.Reschedule(ctx, tx, job)
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM continue_attempts WHERE id = ?`, job.DedupeKey); err != nil {
		return err
	}
	return s.cancelJob(ctx, tx, job)
}

func definitelyRefused(err error) bool {
	var refused *agentrt.StatusError
	if errors.As(err, &refused) {
		return (refused.Code >= 400 && refused.Code < 500) || refused.Reason == "too_late"
	}
	var dial *net.OpError
	return errors.As(err, &dial) && dial.Op == "dial"
}

func (s *Service) waitOutAdmission(admitBy time.Time) bool {
	timer := time.NewTimer(time.Until(admitBy.Add(s.admitMargin)))
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.closing.Done():
		return false
	}
}

func hasNoModel(err error) bool {
	var se *agentrt.StatusError
	return errors.As(err, &se) && se.Code == http.StatusConflict && se.Reason == "no_model"
}
