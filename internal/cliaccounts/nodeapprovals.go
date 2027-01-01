package cliaccounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

const (
	approvalPrefix       = toolapproval.ComputerPrefix
	approvalKeep         = toolapproval.Keep
	maxQuestionsToReturn = 32
)

var nodeQuestionWindow = 5 * time.Second

func approvalRequired(id string) *agenttools.Refusal {
	return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeToolApproval, Params: apierr.Params{"approval": id},
		Message: "this tool changes something, and a change made from a computer's turn waits for its owner's approval (approval: " + id + ")"}
}

func approvalRefused(message string) *agenttools.Refusal {
	return &agenttools.Refusal{Status: http.StatusForbidden, Code: apierr.CodeNodeToolApprovalRefused, Message: message}
}

var (
	errApprovalNotValid = approvalRefused("the owner's approval for this call is not valid any more: the call did not run")
	errApprovalBusy     = approvalRefused("too many questions are waiting for the owner: the call did not run")
	errApprovalShape    = approvalRefused("the arguments of this call are not one object the owner can be shown: the call did not run")
	errApprovalBase     = approvalRefused("deleting a document needs base_version, the version you read: the call did not run")
	errApprovalOff      = &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeToolApproval,
		Message: "this tool changes something, and a change made from a computer's turn waits for its owner's approval, which isn't available yet"}
)

func newApprovalID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return approvalPrefix + hex.EncodeToString(b[:]), nil
}

func isApprovalID(id string) bool { return toolapproval.IsComputerID(id) }

func (s *Service) refuseKeptOff(ctx context.Context, caller agenttools.Caller, args json.RawMessage) error {
	if s.nodeSpaceGate == nil {
		return nil
	}
	for _, space := range toolapproval.TargetSpaces(args) {
		if err := s.nodeSpaceGate(ctx, caller, space); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) admitChange(ctx context.Context, c nodeToolsClaims, name string, args json.RawMessage, approval string, mandatory bool) (agenttools.Caller, error) {
	a, err := s.admitNodeRead(ctx, c, s.clock().UnixMilli())
	if err != nil {
		s.endRefusedCall(ctx, c, err)
		return agenttools.Caller{}, err
	}
	object, shaped := argumentObject(args)
	if approval == "" && a.permissions == "allow_all" && !mandatory {
		a.caller.Last = &changeCheck{s: s, c: c}
		return a.caller, nil
	}
	if !shaped {
		return agenttools.Caller{}, errApprovalShape
	}
	if err := s.refuseKeptOff(ctx, a.caller, args); err != nil {
		return agenttools.Caller{}, err
	}
	if approval == "" && !s.approvals.Load() {
		return agenttools.Caller{}, errApprovalOff
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return agenttools.Caller{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.clock().UnixMilli()
	if a, err = s.admitNodeCall(ctx, tx, c, now); err != nil {
		_ = tx.Rollback()
		s.endRefusedCall(ctx, c, err)
		return agenttools.Caller{}, err
	}
	targets, err := approvalTargets(ctx, tx, args)
	if err != nil {
		return agenttools.Caller{}, err
	}
	hash := approvalHash(name, args)
	if approval != "" {
		if err := claimApproval(ctx, tx, c, approval, name, hash, targets, now); err != nil {
			return agenttools.Caller{}, err
		}
		if err := tx.Commit(); err != nil {
			return agenttools.Caller{}, err
		}
		a.caller.Last = &changeCheck{s: s, c: c, approval: approval, hash: hash, targets: targets, args: args}
		a.caller.Approved = true
		return a.caller, nil
	}
	if name == "delete_doc" && toolapproval.StringMember(args, "base_version") == "" {
		return agenttools.Caller{}, errApprovalBase
	}
	id, err := askApproval(ctx, tx, c, name, hash, targets, object, now)
	if err != nil {
		return agenttools.Caller{}, err
	}
	if err := tx.Commit(); err != nil {
		return agenttools.Caller{}, err
	}
	return agenttools.Caller{}, approvalRequired(id)
}

type changeCheck struct {
	s        *Service
	c        nodeToolsClaims
	approval string
	hash     string
	args     json.RawMessage
	targets  string
}

func (k *changeCheck) Recheck(ctx context.Context) error {
	capped := k.s.nodeAsksAlways(k.c.Node) || k.s.allowAllCapped(ctx, k.c.Workspace)
	tx, err := k.s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	a, err := k.s.admitNodeCall(ctx, tx, k.c, k.s.clock().UnixMilli())
	if refusal := (*agenttools.Refusal)(nil); errors.As(err, &refusal) {
		return errApprovalNotValid
	}
	if err != nil {
		return err
	}
	if k.approval == "" && a.permissions == "allow_all" && !capped {
		return nil
	}
	targets, err := approvalTargets(ctx, tx, k.args)
	if err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM node_tool_approvals WHERE id = ? AND execution = ? AND args_hash = ? AND targets = ? AND state = 'used'`,
		k.approval, k.c.Execution, k.hash, targets).Scan(new(int))
	if errors.Is(err, sql.ErrNoRows) {
		return errApprovalNotValid
	}
	return err
}

const claimApprovalQuery = `UPDATE node_tool_approvals SET state = 'used'
	WHERE id = ? AND state = 'allowed' AND execution = ? AND user_id = ? AND conversation_id = ? AND tool = ?
		AND args_hash = ? AND targets = ? AND expires_at > ?
		AND EXISTS (SELECT 1 ` + dispatchFrom + ` AND t.tools_nonce = ?)`

func claimApproval(ctx context.Context, tx *sql.Tx, c nodeToolsClaims, id, name, hash, targets string, now int64) error {
	res, err := tx.ExecContext(ctx, claimApprovalQuery, id, c.Execution, c.User, c.Conversation, name, hash, targets, now, c.Execution, now, c.Nonce)
	return exactlyOne(res, err, errApprovalNotValid)
}

const (
	retireExpiredQuery = `UPDATE node_tool_approvals SET state = 'expired'
		WHERE execution = ? AND state IN ('pending', 'allowed') AND expires_at <= ?`
	pruneApprovalsQuery = `DELETE FROM node_tool_approvals WHERE user_id = ? AND expires_at < ?`
	liveQuestionQuery   = `SELECT id FROM node_tool_approvals
		WHERE execution = ? AND args_hash = ? AND targets = ? AND state IN ('pending', 'allowed') AND expires_at > ?`
	askApprovalQuery = `INSERT INTO node_tool_approvals
		(id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at)
		SELECT ?, t.execution, t.user_id, t.conversation_id, ?, ?, ?, ?, 'pending', ?, min(?, t.deadline_at)
		` + dispatchJoins + `
		WHERE ` + dispatchWhere + ` AND t.node_id = ? AND t.tools_nonce = ? AND t.user_id = ?
			AND t.workspace_id = ? AND t.conversation_id = ?
			AND (SELECT count(*) FROM node_tool_approvals WHERE execution = t.execution AND state = 'pending' AND expires_at > ?) < ?
			AND (SELECT count(*) FROM node_tool_approvals WHERE user_id = t.user_id AND state = 'pending' AND expires_at > ?) < ?
			AND (SELECT count(*) FROM node_tool_approvals WHERE execution = t.execution) < ?`
)

func askApproval(ctx context.Context, tx *sql.Tx, c nodeToolsClaims, name, hash, targets string, object map[string]json.RawMessage, now int64) (string, error) {
	if _, err := tx.ExecContext(ctx, retireExpiredQuery, c.Execution, now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, pruneApprovalsQuery, c.User, now-approvalKeep.Milliseconds()); err != nil {
		return "", err
	}
	var id string
	err := tx.QueryRowContext(ctx, liveQuestionQuery, c.Execution, hash, targets, now).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	summary, shown := approvalSummary(object, hash)
	if !shown {
		return "", errApprovalShape
	}
	if id, err = newApprovalID(); err != nil {
		return "", err
	}
	res, err := tx.ExecContext(ctx, askApprovalQuery, id, name, hash, targets, summary, now, now+approvalLife.Milliseconds(),
		c.Execution, now, c.Node, c.Nonce, c.User, c.Workspace, c.Conversation,
		now, maxPendingPerTurn, now, maxPendingPerUser, maxQuestionsPerTurn)
	if err := exactlyOne(res, err, errApprovalBusy); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) ServeNodeApprovals() func(ctx context.Context, node int64, token, id string) (string, error) {
	s.approvals.Store(true)
	return s.NodeApproval
}

func (s *Service) AsksNodeApprovals() bool { return s.approvals.Load() }

func (s *Service) NodeApproval(ctx context.Context, node int64, token, id string) (string, error) {
	c, ok := s.readNodeToolsToken(token)
	if !ok || c.Node != node || !isApprovalID(id) {
		return "", errNodeToolsRefused
	}
	var state string
	var expires int64
	now := s.clock().UnixMilli()
	err := s.db.QueryRowContext(ctx, `SELECT p.state, p.expires_at `+dispatchJoins+`
		JOIN node_tool_approvals p ON p.execution = t.execution AND p.user_id = t.user_id
		WHERE p.id = ? AND `+dispatchWhere+nodeAdmissionClaims,
		id, c.Execution, now, c.Node, c.Nonce, c.Deadline, c.User, c.Workspace, c.Conversation, c.Identity).Scan(&state, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNodeToolsRefused
	}
	if err != nil {
		return "", err
	}
	if _, err := conversations.PrincipalOf(ctx, s.db, c.Conversation); errors.Is(err, conversations.ErrInactive) {
		return "", errNodeToolsRefused
	} else if err != nil {
		return "", err
	}
	if (state == "pending" || state == "allowed") && expires <= now {
		return "expired", nil
	}
	return state, nil
}

const serverQuestionsQuery = `SELECT a.id, a.tool, a.summary, a.created_at, min(a.expires_at, t.deadline_at), t.turn_id, t.attempt, t.cli
	FROM node_tool_approvals a JOIN node_turn_live t ON t.execution = a.execution
	WHERE a.user_id = ? AND a.conversation_id = ? AND a.state = 'pending' AND a.expires_at > ? AND t.deadline_at > ?
	ORDER BY a.created_at, a.id LIMIT ?`

func (s *Service) serverQuestions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, error) {
	now := s.clock().UnixMilli()
	rows, err := s.db.QueryContext(ctx, serverQuestionsQuery, user, conversation, now, now, maxQuestionsToReturn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []cliworker.PermissionRequest
	for rows.Next() {
		var q cliworker.PermissionRequest
		var cli string
		var asked, expires int64
		var turn nodeRow
		if err := rows.Scan(&q.ID, &q.Tool, &q.Input, &asked, &expires, &turn.turnID, &turn.attempt, &cli); err != nil {
			return nil, err
		}
		turn.execution = executionOf(turn.turnID, turn.attempt)
		q.InputCut = toolapproval.Cut(q.Input)
		until := time.UnixMilli(expires).UTC()
		q.Turn, q.CLI, q.AskedAt, q.ExpiresAt = turn.wire(), cliworker.CLI(cli), time.UnixMilli(asked), &until
		out = append(out, q)
	}
	return out, rows.Err()
}

const answerApprovalQuery = `UPDATE node_tool_approvals SET state = ?
	WHERE id = ? AND user_id = ? AND conversation_id = ? AND state = 'pending' AND expires_at > ?
		AND EXISTS (SELECT 1 FROM node_turn_live t WHERE t.execution = node_tool_approvals.execution AND t.deadline_at > ?)`

func (s *Service) answerApproval(ctx context.Context, user, conversation int64, id string, allow bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.clock().UnixMilli()
	state := "denied"
	if allow {
		state = "allowed"
	}
	res, err := tx.ExecContext(ctx, answerApprovalQuery, state, id, user, conversation, now, now)
	if err := exactlyOne(res, err, cliworker.ErrNoPermission); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) SetToolApprovals(store *toolapproval.Store) { s.toolApprovals = store }

func (s *Service) toolQuestions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, error) {
	if s.toolApprovals == nil {
		return nil, nil
	}
	pending, err := s.toolApprovals.Waiting(ctx, user, conversation)
	if err != nil {
		return nil, err
	}
	out := make([]cliworker.PermissionRequest, 0, len(pending))
	for _, p := range pending {
		expires := p.ExpiresAt
		out = append(out, cliworker.PermissionRequest{ID: p.ID, Tool: p.Tool, Class: p.Class, Input: p.Summary, InputCut: toolapproval.Cut(p.Summary), AskedAt: p.AskedAt, ExpiresAt: &expires})
	}
	return out, nil
}

func (s *Service) answerToolApproval(ctx context.Context, user, conversation int64, id string, allow bool) error {
	if s.toolApprovals == nil {
		return cliworker.ErrNoPermission
	}
	err := s.toolApprovals.Reply(ctx, user, conversation, id, allow)
	if errors.Is(err, toolapproval.ErrNotFound) {
		return cliworker.ErrNoPermission
	}
	return err
}
