package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

const (
	childTurnKind      = "child"
	childNotAllowed    = "this child conversation can no longer run a coding agent"
	childAccountEnded  = "the owner's permission to use this coding agent account has ended"
	childSpaceLost     = "the owner can no longer write in the space of this child conversation"
	childTurnStopped   = "this child conversation was stopped"
	childPolicyRefuses = "this workspace's agent policy doesn't allow this coding agent"
)

var (
	errChildTurnRuns    = errors.New("the worker has not confirmed that the coding agent's turn ended")
	errChildrenNotReady = errors.New("child conversations are not ready yet")
)

type childTurns struct{ s *Service }

func (s *Service) ChildTurns() unattended.Kind { return childTurns{s} }

func (s *Service) SetChildCLICapability(issue func(conversation, agent, round int64) string) {
	s.childCLICapability = issue
}

func (r *childRun) coding() bool { return isCLIProvider(r.start.Model.Provider) }

func (childTurns) Name() string { return childTurnKind }

func (childTurns) Find(ctx context.Context, tx *sql.Tx, conversation int64, inputs []int64) (unattended.Work, bool, error) {
	var job, round, submission int64
	var open bool
	var provider string
	w := unattended.Work{Conversation: conversation}
	err := tx.QueryRowContext(ctx, `SELECT b.id, b.round, b.owner_id, b.workspace_id, b.provider, b.model, coalesce(d.account, ''), coalesce(d.account_login, 0),
		b.`+childOpen+`, coalesce(c.origin_submission, 0)
		FROM conversations c JOIN conversation_children b ON c.origin = 'child:' || b.id AND c.origin_kind = 'child'
			AND c.owner_id = b.owner_id AND c.workspace_id = b.workspace_id
		LEFT JOIN conversation_delegations d ON d.id = b.delegation WHERE c.id = ?`, conversation).
		Scan(&job, &round, &w.User, &w.Workspace, &provider, &w.Model, &w.Account, &w.Login, &open, &submission)
	if errors.Is(err, sql.ErrNoRows) {
		return unattended.Work{}, false, nil
	}
	if err != nil {
		return unattended.Work{}, false, err
	}
	if !isCLIProvider(provider) || !open && (submission == 0 || !slices.Contains(inputs, submission)) {
		return unattended.Work{}, false, nil
	}
	w.CLI = strings.TrimPrefix(provider, providers.CLIProviderPrefix)
	w.Item = fmt.Sprintf("%d:%d", job, round)
	return w, true, nil
}

func childItem(item string) (job, round int64, err error) {
	left, right, _ := strings.Cut(item, ":")
	if job, err = strconv.ParseInt(left, 10, 64); err != nil {
		return 0, 0, err
	}
	round, err = strconv.ParseInt(right, 10, 64)
	return job, round, err
}

func (k childTurns) Allowed(ctx context.Context, tx *sql.Tx, w unattended.Work) error {
	job, round, err := childItem(w.Item)
	if err != nil {
		return err
	}
	if k.s.childAccess == nil {
		return errChildrenNotReady
	}
	r, err := k.s.loadChild(ctx, tx, schedule.Job{UserID: w.User, WorkspaceID: w.Workspace}, job)
	if errors.Is(err, sql.ErrNoRows) {
		return unattended.Refuse(unattended.ReasonNotAllowed, childNotAllowed)
	}
	if err != nil {
		return err
	}
	switch {
	case r.start.round != round || r.child.Conversation != w.Conversation || r.waiting:
		return unattended.Refuse(unattended.ReasonNotAllowed, childNotAllowed)
	case r.state == "stopping" || r.state == "stopped":
		return unattended.Refuse(unattended.ReasonStopped, childTurnStopped)
	case r.state != "starting" && r.state != "running":
		return unattended.Refuse(unattended.ReasonNotAllowed, childNotAllowed)
	}
	err = k.s.childMayRun(ctx, tx, r)
	if reason, text := childRefusal(err); reason != "" {
		return unattended.Refuse(reason, text)
	}
	return err
}

func (childTurns) Ended(ctx context.Context, tx *sql.Tx, w unattended.Work, end unattended.End) error {
	job, round, err := childItem(w.Item)
	if err != nil {
		return err
	}
	result := childTurnResult(end)
	if result == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversation_children SET result = ? WHERE id = ? AND round = ? AND result <> ? AND `+childOpen, result, job, round, unattended.ReasonUnknown)
	return err
}

var childTurnResults = []string{
	unattended.ReasonLoginRequired, unattended.ReasonLimited, unattended.ReasonBudget, unattended.ReasonUnavailable,
	unattended.ReasonUnknown, unattended.ReasonSpaceLost, unattended.ReasonOutdated, unattended.ReasonNotAllowed,
}

func childTurnResult(end unattended.End) string {
	switch {
	case end.MayHaveRun && (!end.Confirmed || end.Reason == unattended.ReasonUnavailable):
		return unattended.ReasonUnknown
	case end.Reason == unattended.ReasonStopped:
		return ""
	case end.Reason == "" && end.Status == unattended.ReasonLoginRequired:
		return unattended.ReasonLoginRequired
	case end.Reason == "":
		return ""
	case slices.Contains(childTurnResults, end.Reason):
		return end.Reason
	}
	return unattended.ReasonNotAllowed
}

func childRefusal(err error) (reason, text string) {
	switch {
	case err == nil:
		return "", ""
	case errors.Is(err, access.ErrNotFound):
		return unattended.ReasonSpaceLost, childSpaceLost
	case errors.Is(err, ErrInactive), errors.Is(err, ErrShared), errors.Is(err, access.ErrDisabled):
		return unattended.ReasonNotAllowed, childNotAllowed
	case errors.Is(err, ErrChildAccount):
		return unattended.ReasonNotAllowed, childAccountEnded
	}
	if denied, ok := agentpolicy.AsDenied(err); ok {
		return string(denied.Reason), childPolicyRefuses
	}
	return "", ""
}

func (s *Service) childMayRun(ctx context.Context, tx *sql.Tx, r childRun) error {
	if err := s.childEligible(ctx, tx, r); err != nil || !r.coding() {
		return err
	}
	return s.mayUseChildAccount(ctx, tx, r.parent, r.delegation, r.start.Model)
}

func (s *Service) keepChild(ctx context.Context, tx *sql.Tx, r *childRun) error {
	err := s.childMayRun(ctx, tx, *r)
	reason, _ := childRefusal(err)
	if reason == "" {
		return err
	}
	if r.coding() {
		reason = childTurnResult(unattended.End{Reason: reason})
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_children SET result = ? WHERE id = ? AND state = ? AND result = '' AND NOT EXISTS
			(SELECT 1 FROM conversation_delegations d WHERE d.id = delegation AND d.account_ended <> '')`, reason, r.id, r.state); err != nil {
			return err
		}
	}
	return r.set(ctx, tx, "stopping")
}

func childTurnOver(ctx context.Context, q unattended.Querier, job int64) (bool, error) {
	var open bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM unattended_turns WHERE kind = ?1 AND item >= ?2 || ':' AND item < ?2 || ';' AND state <> 'ended')`,
		childTurnKind, strconv.FormatInt(job, 10)).Scan(&open)
	return err == nil && !open, err
}

func (r *childRun) item() string { return fmt.Sprintf("%d:%d", r.id, r.start.round) }

func (r *childRun) launched(ctx context.Context, tx *sql.Tx) (launched bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM unattended_turns WHERE kind = ? AND item = ? AND launches > 0)`,
		childTurnKind, r.item()).Scan(&launched)
	return launched, err
}

func (s *Service) awaitChildTurn(ctx context.Context, job int64) error {
	over, err := childTurnOver(ctx, s.db, job)
	if err == nil && !over {
		err = errChildTurnRuns
	}
	return err
}

func stoppedChild(result string) string {
	switch result {
	case "", unattended.ReasonStopped, unattended.ReasonNotAllowed, unattended.ReasonSpaceLost:
		return "stopped"
	}
	return "failed"
}

func (s *Service) settleCodingChild(ctx context.Context, tx *sql.Tx, r *childRun, state string) (string, error) {
	if err := unattended.StopUnlaunched(ctx, tx, unattended.Work{Kind: childTurnKind, Item: r.item()}, unattended.ReasonStopped); err != nil {
		return "", err
	}
	over, err := childTurnOver(ctx, tx, r.id)
	if err != nil || !over && r.result == unattended.ReasonStopped {
		return "", err
	}
	if over && state == "done" {
		launched, err := r.launched(ctx, tx)
		if err != nil {
			return "", err
		}
		if !launched {
			state, r.result = "failed", unattended.ReasonUnavailable
		}
	}
	err = tx.QueryRowContext(ctx, `UPDATE conversation_children SET result = CASE WHEN result = '' OR ?1 = ?2 THEN ?1 ELSE result END
		WHERE id = ?3 AND round = ?4 AND state = ?5 RETURNING result`, r.result, unattended.ReasonUnknown, r.id, r.start.round, r.state).Scan(&r.result)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !over {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if state == "stopped" || state == "done" && r.result != "" {
		return stoppedChild(r.result), nil
	}
	if state != "done" {
		return state, nil
	}
	if err := s.keepChild(ctx, tx, r); err != nil || r.state == "stopping" {
		return "", err
	}
	return state, nil
}

func notStarted(err error) string {
	switch {
	case isBudgetExceeded(err):
		return unattended.ReasonBudget
	case errors.Is(err, ErrModelUnknown), errors.Is(err, ErrRuntimeOff):
		return unattended.ReasonUnavailable
	}
	reason, _ := childRefusal(err)
	return childTurnResult(unattended.End{Reason: reason})
}

func (s *Service) ChildCLIPrincipal(ctx context.Context, conversation, round int64) (Principal, error) {
	var open bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c JOIN conversation_children b ON c.origin = 'child:' || b.id AND c.origin_kind = 'child'
		WHERE c.id = ? AND b.round = ? AND b.provider LIKE 'cli-%' AND b.`+childOpen+`)`, conversation, round).Scan(&open)
	if err != nil {
		return Principal{}, err
	}
	if !open {
		return Principal{}, ErrInactive
	}
	return PrincipalOf(ctx, s.db, conversation)
}

func EndRestoredChildren(ctx context.Context, tx *sql.Tx) error {
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info('conversation_children') WHERE name = 'result')`).Scan(&ready); err != nil || !ready {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_children SET state = 'failed', prompt = '', result = ?
		WHERE provider LIKE 'cli-%' AND `+childOpen, unattended.ReasonUnknown); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE conversation_delegations SET account_ended = 'access' WHERE account <> '' AND account_ended = '' AND joined = 0`)
	return err
}
