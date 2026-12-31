package conversations

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/schedule"
)

const (
	delegateRequestPrefix = "delegate:"
	wakeRequestPrefix     = "node-wait:"
	jobRequestPrefix      = "node-job:"
	retainedDelegations   = 32
	delegationJobs        = 128
)

func reservedRequestID(id string) bool {
	return strings.HasPrefix(id, "suggestion:") || strings.HasPrefix(id, delegateRequestPrefix) || strings.HasPrefix(id, wakeRequestPrefix) || strings.HasPrefix(id, jobRequestPrefix)
}

func (s *Service) submitDelegated(ctx context.Context, rt Runtime, agent int64, in agentrt.Input, proof string) (int64, bool, error) {
	p, ok := rt.(proofRuntime)
	if !ok {
		return 0, false, ErrInactive
	}
	in.AdmissionProof = proof
	out, err := p.SubmitWithProof(ctx, agent, in)
	return out.SubmissionID, err == nil && out.AdmissionProof == proof, err
}

func (s *Service) reserveDelegation(ctx context.Context, p Principal, request string, choice accountChoice) (bool, string, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return false, "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := privatePrincipal(ctx, tx, p); err != nil {
		return false, "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO conversation_delegations(parent_id,request_id,proof) VALUES (?,?,?) ON CONFLICT DO NOTHING`, p.Conversation, request, hex.EncodeToString(nonce))
	if err != nil {
		return false, "", err
	}
	fresh, err := res.RowsAffected()
	if err != nil {
		return false, "", err
	}
	if err := s.reserveAccount(ctx, tx, p, request, fresh == 1, choice); err != nil {
		return false, "", err
	}
	var proof string
	if err := tx.QueryRowContext(ctx, `SELECT proof FROM conversation_delegations WHERE parent_id=? AND request_id=?`, p.Conversation, request).Scan(&proof); err != nil {
		return false, "", err
	}
	return fresh == 1, proof, tx.Commit()
}

func (s *Service) dropReservation(ctx context.Context, p Principal, request string) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM conversation_delegations WHERE parent_id=? AND request_id=? AND submission=0`, p.Conversation, request)
}

func (s *Service) beginDelegation(ctx context.Context, p Principal, sub int64, request string, admitted bool) (bool, error) {
	if !admitted {
		return false, ErrInactive
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := privatePrincipal(ctx, tx, p); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_delegations SET submission=? WHERE parent_id=? AND request_id=? AND submission=0`, sub, p.Conversation, request); err != nil {
		return false, err
	}
	var bound int64
	if err := tx.QueryRowContext(ctx, `SELECT submission FROM conversation_delegations WHERE parent_id=? AND request_id=?`, p.Conversation, request).Scan(&bound); err != nil || bound != sub {
		return false, ErrInactive
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversation_delegations SET recorded=1 WHERE parent_id=? AND request_id=? AND recorded=0`, p.Conversation, request)
	if err != nil {
		return false, err
	}
	first, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if first == 1 {
		if err := s.recordChildAccount(ctx, tx, p, request); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_delegations AS d WHERE d.parent_id=?1
 AND d.id NOT IN (SELECT id FROM conversation_delegations WHERE parent_id=?1 ORDER BY id DESC LIMIT ?2)
 AND NOT EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id AND `+childOpen+`)
 AND (d.joined=1 OR NOT EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id))`, p.Conversation, retainedDelegations); err != nil {
			return false, err
		}
	}
	return first == 1, tx.Commit()
}

const maxRunInputs = 16

func (s *Service) CallingSubmission(ctx context.Context, p Principal, runInputs []int64) (int64, error) {
	if len(runInputs) == 0 || len(runInputs) > maxRunInputs {
		return 0, ErrInactive
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return 0, err
	}
	for _, sub := range runInputs {
		state, err := rt.SubmissionStatus(ctx, sub)
		request, reserved := strings.CutPrefix(state.RequestID, delegateRequestPrefix)
		if err != nil || !reserved || state.AdmissionProof == "" || state.Status != "placed" || state.ConversationID != p.AgentConversation {
			continue
		}
		var bound int64
		if _, err := s.db.ExecContext(ctx, `UPDATE conversation_delegations SET submission=? WHERE parent_id=? AND request_id=? AND proof=? AND submission=0 AND closed=0 AND joined=0`, sub, p.Conversation, request, state.AdmissionProof); err != nil {
			return 0, err
		}
		err = s.db.QueryRowContext(ctx, `SELECT submission FROM conversation_delegations WHERE parent_id=? AND request_id=? AND closed=0 AND joined=0`, p.Conversation, request).Scan(&bound)
		if err == nil && bound == sub {
			return sub, nil
		}
	}
	return 0, ErrInactive
}

func (s *Service) OpenChild(ctx context.Context, p Principal, submission int64, r ChildRequest) (int64, error) {
	if s.childAccess == nil || strings.TrimSpace(r.Key) == "" {
		return 0, ErrInactive
	}
	unlock, err := s.lockChildQueue(ctx, p.Conversation)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if err := privatePrincipal(ctx, s.db, p); err != nil {
		return 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT id FROM conversation_delegations WHERE parent_id=? AND submission=? AND closed=0 AND joined=0`, p.Conversation, submission).Scan(&r.delegation)
	if err != nil {
		return 0, ErrInactive
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return 0, err
	}
	state, err := rt.SubmissionStatus(ctx, submission)
	if err != nil || state.Status != "placed" || state.ConversationID != p.AgentConversation {
		return 0, ErrInactive
	}
	r.Key = strconv.FormatInt(r.delegation, 10) + "/" + r.Key
	if r.Space == 0 {
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM spaces WHERE workspace_id=? AND owner_id=? AND kind='private'`, p.Workspace, p.User).Scan(&r.Space); err != nil {
			return 0, err
		}
	}
	return s.queueChild(ctx, p, r)
}

func (s *Service) finishDelegations(ctx context.Context, j schedule.Job) error {
	rows, err := s.db.QueryContext(ctx, `SELECT d.id,d.submission,c.agent_id FROM conversation_delegations d JOIN conversations c ON c.id=d.parent_id
 WHERE c.owner_id=? AND c.workspace_id=? AND d.closed=0 AND (`+liveChildAccount+` OR EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id))`, j.UserID, j.WorkspaceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct{ id, sub, agent int64 }
	var groups []pending
	for rows.Next() {
		var g pending
		if err := rows.Scan(&g.id, &g.sub, &g.agent); err != nil {
			return err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range groups {
		rt, err := s.startRuntime(ctx)
		if err != nil {
			break
		}
		state, err := rt.SubmissionStatus(ctx, g.sub)
		if err != nil && !errors.Is(runtimeError(ctx, err), ErrGone) {
			continue
		}
		if err == nil && state.ConversationID == g.agent && (state.Status == "placed" || state.Status == "queued") {
			continue
		}
		if state.ConversationID != g.agent {
			state.Answer = 0
		}
		if err := s.underClaim(ctx, j, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE conversation_delegations SET closed=1,answer_entry=? WHERE id=? AND closed=0", state.Answer, g.id)
			return err
		}); err != nil {
			return err
		}
	}
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE conversation_delegations AS d SET joined=1 WHERE closed=1 AND joined=0
   AND parent_id IN (SELECT id FROM conversations WHERE owner_id=? AND workspace_id=?)
   AND (`+liveChildAccount+` OR EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id))
   AND NOT EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id AND `+childOpen+`)`, j.UserID, j.WorkspaceID)
		return err
	})
}

func (s *Service) childBusy(w http.ResponseWriter, r *http.Request, c Conversation) bool {
	if c.Origin == nil || c.Origin.Kind != "child" {
		return false
	}
	var active bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM conversation_children WHERE 'child:'||id=(SELECT origin FROM conversations WHERE id=?) AND (`+childOpen+` OR (disposition='' AND delegation IN (SELECT id FROM conversation_delegations WHERE joined=0))))
 OR EXISTS(SELECT 1 FROM conversation_child_aborts WHERE agent_id=?)`, c.ID, c.agentID).Scan(&active)
	if err != nil {
		serverError(w, r, err)
		return true
	}
	if active {
		apierr.Write(w, http.StatusConflict, apierr.CodeBadRequest, "this child is still managed by its parent")
	}
	return active
}

func (s *Service) allowDelegation(ctx context.Context, rt Runtime, c Conversation, p Principal, model agentrt.ModelRef) bool {
	_, proofs := rt.(proofRuntime)
	return proofs && s.childAccess != nil && c.Role == RoleOwner && (c.Origin == nil || c.Origin.Kind != "child") && !onOwnersLogin(model.Provider) &&
		privatePrincipal(ctx, s.db, p) == nil && strings.TrimSpace(model.Provider) != ""
}
