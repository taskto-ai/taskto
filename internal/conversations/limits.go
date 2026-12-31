package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

const KindLimitWait schedule.Kind = "conversation.limit"
const MaxLimitWaits = 5
const waitGrace = 24 * time.Hour
const limitRetry = 30 * time.Second

type LimitWait struct {
	Run, Submission, Entry int64
	Principal
	Turn, Source string
	Model        agentrt.ModelRef
	Revision     int64
	Credential   string
	Queue        []string
	Count        int
}

type LimitPlan struct {
	Model   agentrt.ModelRef
	Account string
	At      time.Time
}

type LimitPlanner interface {
	PlanLimit(context.Context, *LimitWait, time.Time) (LimitPlan, error)
}

func WaitEnabled(ctx context.Context, q Querier, user int64) (bool, error) {
	var on bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cli_switching WHERE user_id=? AND wait_for_limit=1)`, user).Scan(&on)
	return on, err
}

func limitKey(id int64) string { return strconv.FormatInt(id, 10) }

func (s *Service) WaitForLimit(ctx context.Context, w LimitWait) error {
	if s.sched == nil {
		return nil
	}
	on, err := WaitEnabled(ctx, s.db, w.User)
	if err != nil || !on {
		return err
	}
	now := s.now()
	planner, ok := s.accounts.(LimitPlanner)
	if !ok {
		return ErrInactive
	}
	plan, err := planner.PlanLimit(ctx, &w, now)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := w.check(ctx, tx); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversations SET last_limit_turn=? WHERE id=? AND last_limit_turn<>?`, w.Turn, w.Conversation, w.Turn)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := s.armLimit(ctx, tx, w, plan.At); err != nil {
		return err
	}
	return tx.Commit()
}

func (w LimitWait) check(ctx context.Context, tx *sql.Tx) error {
	return w.checkWaiting(ctx, tx, "scheduled")
}

func (w LimitWait) checkWaiting(ctx context.Context, tx *sql.Tx, waiting string) error {
	p, err := PrivatePrincipalOf(ctx, tx, w.Conversation)
	if err != nil {
		return err
	}
	on, err := WaitEnabled(ctx, tx, w.User)
	if err != nil {
		return err
	}
	if !on || p != w.Principal {
		return ErrInactive
	}
	if w.Run != 0 {
		return w.routineActive(ctx, tx, waiting)
	}
	return nil
}

func (s *Service) armLimit(ctx context.Context, tx *sql.Tx, w LimitWait, at time.Time) error {
	if w.Count >= MaxLimitWaits {
		return w.notify(ctx, tx)
	}
	if at.IsZero() {
		at = s.now().Add(time.Hour)
	}
	if at.Nanosecond()%int(time.Millisecond) != 0 {
		at = at.Truncate(time.Millisecond).Add(time.Millisecond)
	}
	w.Count++
	payload, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = s.sched.Reschedule(ctx, tx, schedule.Job{UserID: w.User, WorkspaceID: w.Workspace, Kind: KindLimitWait, DedupeKey: limitKey(w.Conversation), RunAt: at, Payload: payload})
	if errors.Is(err, schedule.ErrTooMany) {
		return w.notify(ctx, tx)
	}
	return err
}

func (w LimitWait) notify(ctx context.Context, tx *sql.Tx) error {
	return notifications.Add(ctx, tx, notifications.Notice{UserID: w.User, WorkspaceID: w.Workspace, Kind: notifications.KindLimitWaitEnded,
		Ref: notifications.Ref{Conversation: w.Conversation, ConversationRuntime: w.AgentConversation}, DedupeKey: limitKey(w.Conversation) + ":" + w.Turn})
}

func (c Conversation) fromRoutine() bool {
	return c.Origin != nil && c.Origin.Kind == "routine"
}

func (s *Service) interruptRoutine(ctx context.Context, c Conversation) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET routine_interrupted=1 WHERE id=? AND agent_id=?`, c.ID, c.agentID); err != nil {
		return err
	}
	if _, err := s.sched.Cancel(ctx, tx, c.Owner.ID, KindLimitWait, limitKey(c.ID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) afterManualAction(ctx context.Context, c Conversation) {
	if s.sched != nil && c.fromRoutine() && c.Role == RoleOwner {
		if err := s.interruptRoutine(context.WithoutCancel(ctx), c); err != nil {
			slog.WarnContext(ctx, "conversations: cancelling a routine retry", "conversation", c.ID, "err", err)
		}
	}
}

func (s *Service) cancelLimitWait(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	if s.sched == nil {
		return true
	}
	var err error
	if c.fromRoutine() {
		err = s.interruptRoutine(r.Context(), c)
	} else {
		_, err = s.sched.Cancel(r.Context(), s.db, c.Owner.ID, KindLimitWait, limitKey(c.ID))
	}
	if err != nil {
		serverError(w, r, err)
	}
	return err == nil
}

func (s *Service) armedLimitTurn(ctx context.Context, q schedule.DBTX, c Conversation) (string, error) {
	if s.sched == nil || c.fromRoutine() {
		return "", nil
	}
	job, err := s.sched.Find(ctx, q, c.Owner.ID, KindLimitWait, limitKey(c.ID))
	if errors.Is(err, schedule.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var w LimitWait
	err = json.Unmarshal(job.Payload, &w)
	return w.Turn, err
}

func (s *Service) endLimitWait(ctx context.Context, c Conversation, turn string) {
	if turn == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		armed, err := s.armedLimitTurn(ctx, tx, c)
		if err != nil || armed != turn {
			return err
		}
		_, err = s.sched.Cancel(ctx, tx, c.Owner.ID, KindLimitWait, limitKey(c.ID))
		return err
	})
	if err != nil {
		slog.WarnContext(ctx, "conversations: ending the wait of an answered turn; it drops itself when it is due", "conversation", c.ID, "err", err)
	}
}

type LimitWaitStatus struct {
	At string `json:"at"`
}

func (s *Service) handleLimitWait(w http.ResponseWriter, r *http.Request) {
	c, ok := s.writable(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodDelete {
		if s.cancelLimitWait(w, r, c) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	var at sql.NullString
	err := s.db.QueryRowContext(r.Context(), `SELECT wait_until FROM routine_runs WHERE conversation_id = ? AND state = 'running' AND wait_reason = 'limit' AND `+unattended.WaitsSQL(`routine_runs.conversation_id`), c.ID).Scan(&at)
	if err == nil {
		writeJSON(w, http.StatusOK, LimitWaitStatus{At: at.String})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		serverError(w, r, err)
		return
	}
	err = s.db.QueryRowContext(r.Context(), `SELECT run_at FROM scheduled_jobs WHERE user_id=? AND workspace_id=? AND kind=? AND dedupe_key=? AND state IN ('pending','running')`, c.Owner.ID, c.WorkspaceID, KindLimitWait, limitKey(c.ID)).Scan(&at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, LimitWaitStatus{At: at.String})
}

func (s *Service) wakeLimit(ctx context.Context, j schedule.Job) error {
	var w LimitWait
	if err := json.Unmarshal(j.Payload, &w); err != nil {
		return schedule.Permanent(err)
	}
	if w.User != j.UserID || w.Workspace != j.WorkspaceID || limitKey(w.Conversation) != j.DedupeKey {
		return schedule.ErrAccessLost
	}
	err := s.resumeLimit(ctx, j, w)
	if errors.Is(err, ErrInactive) {
		return nil
	}
	return dropLost(err)
}

func (s *Service) resumeLimit(ctx context.Context, j schedule.Job, w LimitWait) error {
	release, err := s.gate.Use(ctx, w.Conversation)
	if err != nil {
		return err
	}
	defer release()
	done, err := s.holdModel(ctx, w.Conversation)
	if err != nil {
		return err
	}
	defer done()
	unlock, ok := s.lock(ctx, w.Conversation)
	if !ok {
		return ctx.Err()
	}
	defer unlock()
	if err := s.underClaim(ctx, j, func(tx *sql.Tx) error { return w.check(ctx, tx) }); err != nil {
		return err
	}
	if s.now().After(j.RunAt.Add(waitGrace)) {
		if w.Run != 0 {
			return nil
		}
		return s.underClaim(ctx, j, func(tx *sql.Tx) error { return w.notify(ctx, tx) })
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	current, err := rt.Model(ctx, w.AgentConversation)
	if err != nil || current.ModelRef != w.Model || w.Run == 0 && current.Revision != w.Revision {
		return err
	}
	if w.Run != 0 {
		w.Revision = current.Revision
	}
	entry, err := lastReply(ctx, rt, w.AgentConversation)
	if err != nil || entry == 0 {
		return err
	}
	effort, err := s.effortNow(ctx, w.Conversation)
	if err != nil {
		return err
	}
	if w.Run != 0 {
		if w.Entry != entry {
			return nil
		}
		if err := s.routineModel(ctx, w); err != nil {
			return err
		}
		return s.admitLimitWait(ctx, rt, j, w, LimitPlan{Model: w.Model}, entry, effort)
	}
	planner, ok := s.accounts.(LimitPlanner)
	if !ok {
		return ErrInactive
	}
	plan, err := planner.PlanLimit(ctx, &w, s.now())
	if err != nil {
		return err
	}
	if plan.Account == "" {
		return s.underClaim(ctx, j, func(tx *sql.Tx) error {
			if plan.At.IsZero() {
				return w.notify(ctx, tx)
			}
			return s.armLimit(ctx, tx, w, plan.At)
		})
	}
	return s.admitLimitWait(ctx, rt, j, w, plan, entry, effort)
}

func lastReply(ctx context.Context, rt Runtime, id int64) (int64, error) {
	for before := int64(0); ; {
		raw, err := rt.Entries(ctx, id, before, maxPageEntries)
		if err != nil {
			return 0, err
		}
		var page struct {
			Entries []struct {
				ID   int64
				Kind string
			}
			Before int64
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return 0, err
		}
		for i := len(page.Entries) - 1; i >= 0; i-- {
			if e := page.Entries[i]; e.Kind != "taskto.note" {
				return e.ID, nil
			}
		}
		if page.Before == 0 || len(page.Entries) == 0 {
			return 0, nil
		}
		before = page.Entries[0].ID
	}
}

func (s *Service) admitLimitWait(ctx context.Context, rt Runtime, j schedule.Job, w LimitWait, plan LimitPlan, entry int64, effort string) error {
	by := time.Now().Add(s.admitLimit)
	ctx, cancel := context.WithDeadline(ctx, by)
	defer cancel()
	held, err := s.reserveTurn(ctx, w.Principal, plan.Model)
	if isBudgetExceeded(err) {
		return s.endWaitOverBudget(ctx, j, w)
	}
	if err != nil {
		return err
	}
	mayRun := false
	defer func() {
		if !mayRun {
			held.Release(ctx)
		}
	}()
	tools, err := s.continueTools(ctx, w.Principal, plan.Model.Provider)
	if err != nil {
		return err
	}
	a, err := s.beginAttempt(ctx, w.Principal, plan.Model, entry, w.Revision, by, func(tx *sql.Tx, id string) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		if err := w.check(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE continue_attempts SET wait_count=?,wait_account=? WHERE id=?`, w.Count, plan.Account, id); err != nil {
			return err
		}
		if w.Run == 0 {
			return s.watchRuns(ctx, tx, w.Conversation)
		}
		_, err := tx.ExecContext(ctx, `UPDATE routine_runs SET waiting=? WHERE id=?`, id, w.Run)
		return err
	})
	if err != nil {
		return err
	}
	a.reservation = held
	sent := a
	if w.Run != 0 {
		if err := s.underClaim(ctx, j, func(tx *sql.Tx) error { return w.checkWaiting(ctx, tx, a.id) }); err != nil {
			return err
		}
		sent.held = func(ctx context.Context, tx *sql.Tx) error { return s.sched.Claim(ctx, tx, j) }
	}
	sub, _, err := rt.Continue(ctx, w.AgentConversation, a.id, w.Revision, plan.Model, entry, agentrt.WithEffort(effort), tools, func(b *agentrt.ContinueBody) {
		b.Automatic = true
		if w.Run == 0 {
			b.LimitTurn = w.Turn
		} else {
			b.LimitSubmission = w.Submission
		}
	})
	if err != nil {
		cause := err
		if sub, err = s.continueOutcome(ctx, rt, sent, cause); err != nil {
			mayRun = !definitelyRefused(cause)
			if mayRun {
				held.Unknown(ctx)
			}
			return s.afterRefusedWait(ctx, j, w, a.id, cause, err)
		}
	}
	mayRun = true
	if err := s.underClaim(ctx, j, func(tx *sql.Tx) error { return s.cancelJob(ctx, tx, j) }); err != nil {
		return err
	}
	s.admitAttempt(context.WithoutCancel(ctx), rt, a, sub)
	return nil
}

func (s *Service) endWaitOverBudget(ctx context.Context, j schedule.Job, w LimitWait) error {
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		if w.Run == 0 {
			return w.notify(ctx, tx)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET error_code = ? WHERE id = ? AND state = 'running' AND error_code = ''`, string(apierr.CodeRoutineBudgetHit), w.Run); err != nil {
			return err
		}
		return s.cancelJob(ctx, tx, j)
	})
}

func (s *Service) afterRefusedWait(ctx context.Context, j schedule.Job, w LimitWait, attempt string, cause, err error) error {
	var refused *agentrt.StatusError
	if !errors.As(cause, &refused) || refused.Code != http.StatusConflict {
		return err
	}
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		if refused.Reason != "busy" {
			return s.cancelJob(ctx, tx, j)
		}
		if w.Run != 0 {
			again, err := s.rewaitRoutine(ctx, tx, w, attempt)
			if err != nil {
				return err
			}
			if !again {
				return s.cancelJob(ctx, tx, j)
			}
		}
		return s.armLimit(ctx, tx, w, s.now().Add(limitRetry))
	})
}
