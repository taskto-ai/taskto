package conversations

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

const (
	childrenKind schedule.Kind = "conversation.children"
	childLook                  = 250 * time.Millisecond
	childSettle                = 3 * time.Second
	childRetry                 = 5 * time.Second
)

func (s *Service) EnableChildren(ctx context.Context, sch *schedule.Service, spaces *access.Checker) error {
	if err := sch.RegisterServer(childrenKind, s.runChildren); err != nil {
		return err
	}
	s.sched, s.childAccess = sch, spaces
	s.childLook, s.childSettle = childLook, childSettle
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, pendingChildren)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, workspace int64
		if err := rows.Scan(&owner, &workspace); err != nil {
			return err
		}
		if err := s.armChildren(ctx, tx, owner, workspace); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func childrenKey(workspace int64) string { return strconv.FormatInt(workspace, 10) }

func (s *Service) armChildren(ctx context.Context, tx *sql.Tx, user, ws int64) error {
	key := childrenKey(ws)
	old, err := s.sched.Find(ctx, tx, user, childrenKind, key)
	if err == nil && old.State == schedule.StateRunning {
		return nil
	}
	if err == nil && old.State == schedule.StatePending && !old.RunAt.After(s.sched.Now()) {
		return nil
	}
	if err != nil && !errors.Is(err, schedule.ErrNotFound) {
		return err
	}
	_, err = s.sched.Reschedule(ctx, tx, schedule.Job{Kind: childrenKind, UserID: user, WorkspaceID: ws, DedupeKey: key, RunAt: s.sched.Now()})
	return err
}

func (s *Service) childProgress(ctx context.Context, j schedule.Job) (fingerprint string, busy bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT
	coalesce((SELECT group_concat(id||':'||state||':'||round||':'||waiting||':'||(question<>''), ',') FROM (SELECT id,state,round,waiting,question FROM conversation_children
			WHERE owner_id=?1 AND workspace_id=?2 AND (`+childOpen+` OR delegation IN (SELECT id FROM conversation_delegations WHERE joined=0)) ORDER BY id)), '')
	||'|'||coalesce((SELECT group_concat(id||':'||closed, ',') FROM (SELECT d.id,d.closed FROM conversation_delegations d JOIN conversations c ON c.id=d.parent_id
			WHERE c.owner_id=?1 AND c.workspace_id=?2 AND d.joined=0 ORDER BY d.id)), ''),
	EXISTS(SELECT 1 FROM conversation_children WHERE owner_id=?1 AND workspace_id=?2 AND waiting=0 AND `+childOpen+`)
		OR EXISTS(SELECT 1 FROM conversation_child_aborts WHERE owner_id=?1 AND workspace_id=?2)`, j.UserID, j.WorkspaceID).Scan(&fingerprint, &busy)
	return fingerprint, busy, err
}

func (s *Service) lookAgain(ctx context.Context, j schedule.Job, last *string, moved *time.Time) (bool, error) {
	if s.childSettle <= 0 {
		return false, nil
	}
	fingerprint, busy, err := s.childProgress(ctx, j)
	if err != nil {
		return false, err
	}
	changed := fingerprint != *last
	if changed {
		*last, *moved = fingerprint, time.Now()
	}
	if !busy && !changed || time.Since(*moved) >= s.childSettle {
		return false, nil
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 10*time.Second {
		return false, nil
	}
	timer := time.NewTimer(s.childLook)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, nil
	case <-timer.C:
		return true, nil
	}
}

func (s *Service) runChildren(ctx context.Context, j schedule.Job) error {
	last, moved := "", time.Now()
	for {
		if err := s.passChildren(ctx, j); err != nil || ctx.Err() != nil {
			return dropLost(err)
		}
		again, err := s.lookAgain(ctx, j, &last, &moved)
		if err != nil {
			return err
		}
		if !again {
			break
		}
	}
	return dropLost(s.underClaim(ctx, j, func(tx *sql.Tx) error {
		var more bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+pendingChildren+`) WHERE owner_id = ? AND workspace_id = ?)`, j.UserID, j.WorkspaceID).Scan(&more); err != nil {
			return err
		}
		if !more {
			return s.cancelJob(ctx, tx, j)
		}
		j.RunAt = s.sched.Now().Add(childRetry)
		_, err := s.sched.Reschedule(ctx, tx, j)
		return err
	}))
}

func (s *Service) passChildren(ctx context.Context, j schedule.Job) error {
	if err := s.cleanupChildren(ctx, j); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM conversation_children WHERE owner_id = ? AND workspace_id = ? AND `+childOpen+`
		ORDER BY failures, state = 'queued', id`, j.UserID, j.WorkspaceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, id := range ids {
		if deadline, ok := ctx.Deadline(); i > 0 && ok && time.Until(deadline) < 9*time.Second {
			break
		}
		if err := s.stepChild(ctx, j, id); errors.Is(err, schedule.ErrClaimLost) || ctx.Err() != nil {
			return err
		}
	}
	return s.finishDelegations(ctx, j)
}

type childRun struct {
	id, generation, submission int64
	parent, child              Principal
	state                      string
	waiting                    bool
	reply, request, result     string
	delegation                 int64
	start                      Start
}

func (s *Service) loadChild(ctx context.Context, tx *sql.Tx, j schedule.Job, id int64) (childRun, error) {
	r := childRun{id: id, parent: Principal{Workspace: j.WorkspaceID, User: j.UserID}}
	r.child = r.parent
	st := &r.start
	st.Workspace, st.User = j.WorkspaceID, j.UserID
	st.Origin = Origin{Kind: "child", Key: "child:" + strconv.FormatInt(id, 10)}
	err := tx.QueryRowContext(ctx, `SELECT b.parent_id, b.parent_agent, b.space_id, b.generation, b.state, b.title, b.prompt, b.provider, b.model,b.effort,b.waiting,b.round,b.from_owner,b.delegation IS NOT NULL,coalesce(b.delegation,0),
		CASE WHEN b.provider LIKE 'cli-%' THEN coalesce((SELECT account FROM conversation_delegations WHERE id=b.delegation),'') ELSE '' END, b.result,
		coalesce(c.id, 0), coalesce(c.agent_id, 0), coalesce(c.origin_submission, 0)
		FROM conversation_children b LEFT JOIN conversations c ON c.origin = ? AND c.origin_kind = 'child'
		AND c.owner_id = b.owner_id AND c.workspace_id = b.workspace_id AND c.origin_space_id = b.space_id
		WHERE b.id = ? AND b.owner_id = ? AND b.workspace_id = ?`, st.Origin.Key, id, j.UserID, j.WorkspaceID).
		Scan(&r.parent.Conversation, &r.parent.AgentConversation, &st.Origin.SpaceID, &r.generation, &r.state, &st.Title, &st.Prompt,
			&st.Model.Provider, &st.Model.ModelID, &st.effort, &r.waiting, &st.round, &st.fromOwner, &st.delegated, &r.delegation, &st.Model.Account, &r.result, &r.child.Conversation, &r.child.AgentConversation, &r.submission)
	r.request = originRequestID(st.Origin.Key, st.round)
	return r, err
}

func (s *Service) childEligible(ctx context.Context, tx *sql.Tx, r childRun) error {
	gen, err := s.childSpace(ctx, tx, r.parent, r.start.Origin.SpaceID)
	if err != nil {
		return err
	}
	if gen != r.generation {
		return ErrInactive
	}
	if r.child.Conversation != 0 {
		return privatePrincipal(ctx, tx, r.child)
	}
	return nil
}

func (s *Service) childGuard(j schedule.Job, id int64) claim {
	return func(ctx context.Context, tx *sql.Tx) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		r, err := s.loadChild(ctx, tx, j, id)
		if err != nil {
			return err
		}
		if r.state != "starting" {
			return ErrInactive
		}
		return s.childMayRun(ctx, tx, r)
	}
}

func (r *childRun) set(ctx context.Context, tx *sql.Tx, state string) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversation_children SET state = ?, prompt = CASE WHEN ? IN ('queued', 'starting') THEN prompt ELSE '' END
		WHERE id = ? AND round = ? AND state = ?`, state, state, r.id, r.start.round, r.state)
	r.state = state
	return err
}

func (r *childRun) reserve(ctx context.Context, tx *sql.Tx) error {
	var lost, waiting bool
	var taken int
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(b.state IN ('failed', 'stopping', 'stopped')), 0), coalesce(max(b.state <> 'done'), 0),
		(SELECT count(*) FROM conversation_children WHERE owner_id = ?1 AND waiting = 0 AND state IN ('starting','running','stopping'))
			+ (SELECT count(*) FROM conversation_child_aborts WHERE owner_id = ?1)
		FROM conversation_dependencies d JOIN conversation_children b ON b.id = d.prerequisite WHERE d.child_id = ?2`,
		r.parent.User, r.id).Scan(&lost, &waiting, &taken)
	switch {
	case err != nil:
		return err
	case lost:
		return r.set(ctx, tx, "failed")
	case waiting || taken >= childCapacity:
		return nil
	default:
		return r.set(ctx, tx, "starting")
	}
}

func (s *Service) advanceChild(ctx context.Context, j schedule.Job, id int64) error {
	var r childRun
	err := s.underClaim(ctx, j, func(tx *sql.Tx) error {
		var err error
		r, err = s.loadChild(ctx, tx, j, id)
		if err != nil || r.state == "stopping" {
			return err
		}
		if r.state == "queued" {
			disabled, err := s.childAccess.DisabledTx(ctx, tx, j.UserID)
			if err != nil || disabled {
				return err
			}
		}
		if err := s.keepChild(ctx, tx, &r); err != nil || r.state == "stopping" {
			return err
		}
		if r.state == "queued" {
			return r.reserve(ctx, tx)
		}
		if r.state == "starting" && r.submission != 0 {
			return r.set(ctx, tx, "running")
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.waiting && r.state == "running" {
		return nil
	}
	state, err := s.driveChild(ctx, j, &r)
	if err != nil || state == "" {
		return err
	}
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		if r.coding() && state != "running" {
			settled, err := s.settleCodingChild(ctx, tx, &r, state)
			if err != nil || settled == "" {
				return err
			}
			state = settled
		}
		if state == "done" {
			_, err := tx.ExecContext(ctx, `UPDATE conversation_children SET reply=?,waiting=question<>'',
      state=CASE WHEN question='' THEN 'done' ELSE 'running' END WHERE id=? AND round=? AND state='running'`, r.reply, r.id, r.start.round)
			return err
		}
		return r.set(ctx, tx, state)
	})
}

func (s *Service) driveChild(ctx context.Context, j schedule.Job, r *childRun) (string, error) {
	if r.state == "starting" {
		return s.startChild(ctx, j, r)
	}
	if r.state == "running" {
		if r.child.Conversation == 0 || r.submission == 0 {
			return "failed", nil
		}
		ref := Ref{User: j.UserID, Workspace: j.WorkspaceID, Conversation: r.child.Conversation, OriginKey: r.start.Origin.Key}
		out, err := s.Outcome(ctx, ref, r.submission, 0)
		switch {
		case errors.Is(err, ErrGone), errors.Is(err, errNotFound):
			return "failed", nil
		case err != nil || !out.Settled:
			return "", err
		case out.Succeeded():
			r.reply = out.Reply
			if len(r.reply) > 8192 {
				chars := []rune(r.reply)
				r.reply = string(chars[:min(8192, len(chars))])
			}
			return "done", nil
		default:
			if out.Result != TurnFailed && (r.result == "" || out.Result == TurnEffectsUnknown) {
				r.result = string(out.Result)
			}
			return "failed", nil
		}
	}
	if r.state != "stopping" {
		return "", nil
	}
	if r.child.Conversation == 0 {
		return "stopped", nil
	}
	if err := s.abortChild(ctx, *r); err != nil {
		return "", err
	}
	return "stopped", nil
}

func (s *Service) abortChild(ctx context.Context, r childRun) error {
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	target := agentrt.SubmissionTarget{SubmissionID: r.submission}
	if r.submission == 0 {
		target.RequestID = r.request
	}
	if err := rt.AbortSubmission(ctx, r.child.AgentConversation, target); err != nil && !errors.Is(runtimeError(ctx, err), ErrGone) {
		return runtimeError(ctx, err)
	}
	return nil
}

func (s *Service) startChild(ctx context.Context, j schedule.Job, r *childRun) (string, error) {
	release, err := s.gate.Use(ctx, r.parent.Conversation)
	if err != nil {
		return "", err
	}
	defer release()
	choices, err := s.childModels(ctx, *r)
	if err != nil {
		return "", ErrRuntimeDown
	}
	st := r.start
	for _, choice := range choices {
		if choice.Provider != st.Model.Provider || !choice.Has(st.Model.ModelID) {
			continue
		}
		st.parentID = r.parent.Conversation
		st.Guard = s.childGuard(j, r.id)
		_, err = s.start(ctx, st)
		switch {
		case err == nil:
			return "running", nil
		case errors.Is(err, ErrModelUnknown), errors.Is(err, ErrRuntimeOff), isPolicyDenied(err), isBudgetExceeded(err):
			r.result = notStarted(err)
			return "failed", nil
		case errors.Is(err, ErrRuntimeDown), errors.Is(err, schedule.ErrClaimLost), ctx.Err() != nil:
			return "", err
		default:
			r.result = notStarted(err)
			return "stopping", nil
		}
	}
	if r.child.Conversation != 0 {
		return "stopping", nil
	}
	return "failed", nil
}

func (s *Service) childModels(ctx context.Context, r childRun) ([]providers.Choice, error) {
	if !r.coding() {
		return s.runnableModels(ctx, r.parent)
	}
	if s.childLogins == nil || s.childCLICapability == nil {
		return nil, nil
	}
	return []providers.Choice{{Provider: r.start.Model.Provider, Models: []providers.ModelChoice{{ID: r.start.Model.ModelID}}}}, nil
}

func (s *Service) lockChildQueue(ctx context.Context, parent int64) (func(), error) {
	return s.lockOrigin(ctx, "child-queue:"+strconv.FormatInt(parent, 10))
}

func (s *Service) stopChildren(ctx context.Context, p Principal) error {
	if s.childAccess == nil {
		return nil
	}
	unlock, err := s.lockChildQueue(ctx, p.Conversation)
	if err != nil {
		return err
	}
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_delegations SET closed=1 WHERE parent_id=? AND EXISTS(SELECT 1 FROM conversations WHERE id=? AND agent_id=? AND owner_id=? AND workspace_id=?)`, p.Conversation, p.Conversation, p.AgentConversation, p.User, p.Workspace); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversation_children SET state = 'stopping', prompt = ''
		WHERE owner_id = ?1 AND workspace_id = ?2 AND state IN ('queued','starting','running') AND (parent_id = ?3 AND parent_agent = ?4
			OR 'child:' || id = (SELECT origin FROM conversations WHERE id = ?3 AND agent_id = ?4 AND origin_kind = 'child' AND owner_id = ?1 AND workspace_id = ?2))`,
		p.User, p.Workspace, p.Conversation, p.AgentConversation)
	if err != nil {
		return err
	}
	return tx.Commit()
}
