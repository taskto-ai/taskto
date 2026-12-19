package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

var retryableLimit = regexp.MustCompile(`(?i)rate.?limit|too many requests|usage limit|quota (exceeded|reached)`)

func providerLimit(message string) bool {
	text := classifiable(message)
	if code := statusOf(text); code != "" {
		return code == "429"
	}
	return failureCode(message) == "limit" && retryableLimit.MatchString(text)
}

func (s *Service) routineLimit(ctx context.Context, rt Runtime, ref Ref, agent, sub int64, detail json.RawMessage) *LimitWait {
	var message string
	if json.Unmarshal(detail, &message) != nil || !providerLimit(message) {
		return nil
	}
	if on, err := WaitEnabled(ctx, s.db, ref.User); err != nil || !on {
		return nil
	}
	state, err := rt.Model(ctx, agent)
	if err != nil || isCLIProvider(state.Provider) || state.Account != "" {
		return nil
	}
	entry, err := lastReply(ctx, rt, agent)
	if err != nil || entry == 0 {
		return nil
	}
	credential, err := providers.Fingerprint(ctx, s.db, state.Provider)
	if err != nil {
		return nil
	}
	return &LimitWait{Principal: Principal{Conversation: ref.Conversation, AgentConversation: agent, User: ref.User, Workspace: ref.Workspace}, Model: state.ModelRef, Revision: state.Revision, Submission: sub, Entry: entry, Credential: credential}
}

func (w LimitWait) sameCredential(ctx context.Context, tx *sql.Tx) error {
	credential, err := providers.Fingerprint(ctx, tx, w.Model.Provider)
	if errors.Is(err, providers.ErrCredentialGone) {
		return ErrInactive
	}
	if err != nil {
		return err
	}
	if credential != w.Credential {
		return ErrInactive
	}
	return nil
}

func (w LimitWait) routineActive(ctx context.Context, tx *sql.Tx, waiting string) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM routine_runs rr
 JOIN routines r ON r.id=rr.routine_id JOIN conversations c ON c.id=rr.conversation_id
 WHERE rr.id=? AND rr.submission_id=? AND rr.conversation_id=? AND c.origin='routine-run:'||rr.id AND c.origin_routine_id=r.id
 AND c.routine_interrupted=0 AND r.owner_id=? AND r.workspace_id=? AND r.paused_at IS NULL
 AND rr.state='running' AND rr.error_code='' AND rr.waiting=? AND rr.wait_count=?)`, w.Run, w.Submission, w.Conversation, w.User, w.Workspace, waiting, w.Count).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInactive
	}
	return w.sameCredential(ctx, tx)
}

func (s *Service) routineModel(ctx context.Context, w LimitWait) error {
	if isCLIProvider(w.Model.Provider) || w.Model.Account != "" {
		return ErrInactive
	}
	if err := s.usableModel(ctx, w.User, w.Workspace, w.Model.Provider, w.Model.ModelID); err != nil {
		if _, denied := agentpolicy.AsDenied(err); denied || errors.Is(err, ErrModelUnknown) {
			return ErrInactive
		}
		return err
	}
	choices, err := s.runnableModels(ctx, w.Principal)
	if err != nil {
		return err
	}
	for _, c := range choices {
		if c.Provider != w.Model.Provider || c.Scope == providers.ScopeCLI || c.State != "" && c.State != providers.StateReady {
			continue
		}
		for _, models := range [][]providers.ModelChoice{c.Models, c.Listed} {
			for _, m := range models {
				if m.ID == w.Model.ModelID && (m.State == "" || m.State == providers.StateReady) {
					return nil
				}
			}
		}
	}
	return ErrInactive
}

func (w LimitWait) ScheduleRoutine(ctx context.Context, tx *sql.Tx, sch *schedule.Service, run int64, count int) error {
	w.Run, w.Count = run, count+1
	if w.Count > MaxLimitWaits || w.Submission <= 0 || w.Entry <= 0 || isCLIProvider(w.Model.Provider) {
		return ErrInactive
	}
	res, err := tx.ExecContext(ctx, `UPDATE routine_runs SET waiting='scheduled',wait_count=wait_count+1 WHERE id=? AND waiting='' AND wait_count=?`, run, count)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrInactive
	}
	if err := w.check(ctx, tx); err != nil {
		return err
	}
	payload, err := json.Marshal(w)
	if err != nil {
		return err
	}
	created, err := sch.Schedule(ctx, tx, schedule.Job{Kind: KindLimitWait, UserID: w.User, WorkspaceID: w.Workspace, DedupeKey: limitKey(w.Conversation), Payload: payload, RunAt: sch.Now().Add(time.Hour)})
	if err != nil {
		return err
	}
	if !created {
		return ErrInactive
	}
	return nil
}

func (s *Service) rewaitRoutine(ctx context.Context, tx *sql.Tx, w LimitWait, attempt string) (bool, error) {
	if w.Count >= MaxLimitWaits {
		return false, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE routine_runs SET waiting='scheduled',wait_count=wait_count+1 WHERE id=? AND waiting=? AND wait_count=?`, w.Run, attempt, w.Count)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func RoutineWaiting(ctx context.Context, tx *sql.Tx, sch *schedule.Service, user, conversation, run int64, waiting string) (bool, error) {
	if waiting != "scheduled" {
		var pending bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM continue_attempts WHERE id=? AND conversation_id=? AND state='pending')`, waiting, conversation).Scan(&pending)
		return pending, err
	}
	j, err := sch.Find(ctx, tx, user, KindLimitWait, limitKey(conversation))
	if errors.Is(err, schedule.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var w LimitWait
	if err := json.Unmarshal(j.Payload, &w); err != nil {
		return false, err
	}
	return w.Run == run && (j.State == schedule.StateRunning || j.State == schedule.StatePending), nil
}
