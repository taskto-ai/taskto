package cliaccounts

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

const (
	approvalPrefix    = "na_"
	approvalLife      = 20 * time.Minute
	approvalKeep      = time.Hour
	maxPendingPerTurn = 8

	maxQuestionsPerTurn  = 128
	maxQuestionsToReturn = 32
)

var (
	nodeQuestionWindow = 5 * time.Second
	maxPendingPerUser  = 32
)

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

func approvalHash(name string, args json.RawMessage) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|", len(name), name)
	_, _ = h.Write(args)
	return hex.EncodeToString(h.Sum(nil))
}

func newApprovalID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return approvalPrefix + hex.EncodeToString(b[:]), nil
}

func isApprovalID(id string) bool { return strings.HasPrefix(id, approvalPrefix) }

func argumentObject(args json.RawMessage) (map[string]json.RawMessage, bool) {
	if len(bytes.TrimSpace(args)) == 0 {
		return map[string]json.RawMessage{}, true
	}
	d := json.NewDecoder(bytes.NewReader(args))
	var object map[string]json.RawMessage
	if d.Decode(&object) != nil || object == nil {
		return nil, false
	}
	return object, true
}

var targetPaths = [][]string{{"board", "space_id"}, {"destination_space_id"}, {"space_id"}}

type rower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func member(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return nil, false
	}
	for name, value := range object {
		if strings.EqualFold(name, key) {
			return value, true
		}
	}
	return nil, false
}

func stringMember(args json.RawMessage, key string) string {
	raw, _ := member(args, key)
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func targetSpaces(args json.RawMessage) []int64 {
	var ids []int64
	for _, path := range targetPaths {
		raw, ok := args, true
		for _, key := range path {
			if raw, ok = member(raw, key); !ok {
				break
			}
		}
		var id int64
		if ok && json.Unmarshal(raw, &id) == nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Service) refuseKeptOff(ctx context.Context, caller agenttools.Caller, args json.RawMessage) error {
	if s.nodeSpaceGate == nil {
		return nil
	}
	for _, space := range targetSpaces(args) {
		if err := s.nodeSpaceGate(ctx, caller, space); err != nil {
			return err
		}
	}
	return nil
}

func approvalTargets(ctx context.Context, q rower, args json.RawMessage) (string, error) {
	var parts []string
	for _, path := range targetPaths {
		raw, ok := args, true
		for _, key := range path {
			if raw, ok = member(raw, key); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		var id int64
		if json.Unmarshal(raw, &id) != nil {
			parts = append(parts, strings.Join(path, ".")+"=?")
			continue
		}
		var generation int64
		err := q.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ?`, id).Scan(&generation)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		parts = append(parts, fmt.Sprintf("%s=%d:%d", strings.Join(path, "."), id, generation))
	}
	var space int64
	if raw, ok := member(args, "space_id"); ok {
		_ = json.Unmarshal(raw, &space)
	}
	for _, key := range []string{"path", "from"} {
		name := stringMember(args, key)
		if name == "" {
			continue
		}
		var removed int64
		err := q.QueryRowContext(ctx, `SELECT COALESCE(max(r.id), 0) FROM document_removals r JOIN spaces s ON s.id = r.space_id AND s.generation = r.space_generation
			WHERE r.space_id = ? AND r.path = ?`, space, name).Scan(&removed)
		if err != nil {
			return "", err
		}
		if removed > 0 {
			parts = append(parts, fmt.Sprintf("%s.removed=%d", key, removed))
		}
	}
	return strings.Join(parts, ";"), nil
}

func (s *Service) admitChange(ctx context.Context, c nodeToolsClaims, name string, args json.RawMessage, approval string) (agenttools.Caller, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return agenttools.Caller{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.clock().UnixMilli()
	a, err := s.admitNodeCall(ctx, tx, c, now)
	if err != nil {
		_ = tx.Rollback()
		s.endRefusedCall(ctx, c, err)
		return agenttools.Caller{}, err
	}
	object, shaped := argumentObject(args)
	if approval == "" && a.permissions == "allow_all" {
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
		return a.caller, nil
	}
	if name == "delete_doc" && stringMember(args, "base_version") == "" {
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
	if k.approval == "" && a.permissions == "allow_all" {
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

func exactlyOne(res sql.Result, err, otherwise error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return otherwise
	}
	return nil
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

const serverQuestionsQuery = `SELECT a.id, a.tool, a.summary, a.created_at, t.turn_id, t.attempt, t.cli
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
		var asked int64
		var turn nodeRow
		if err := rows.Scan(&q.ID, &q.Tool, &q.Input, &asked, &turn.turnID, &turn.attempt, &cli); err != nil {
			return nil, err
		}
		turn.execution = executionOf(turn.turnID, turn.attempt)
		q.Turn, q.CLI, q.AskedAt = turn.wire(), cliworker.CLI(cli), time.UnixMilli(asked)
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

const (
	summaryBudget = 2048
	summaryTail   = 80
	maxShownKeys  = 16
	maxValueShare = 200
	minValueShare = 24
	keyShare      = 48
	lineOverhead  = 72
)

var contentKeys = map[string]bool{"content": true, "body": true, "prompt": true, "message": true, "definition": true, "board": true, "context": true}

func approvalSummary(object map[string]json.RawMessage, hash string) (string, bool) {
	if len(object) > maxShownKeys {
		return "", false
	}
	var scalars, content []string
	for key, raw := range object {
		if isScalar(raw) && !contentKeys[strings.ToLower(key)] {
			scalars = append(scalars, key)
		} else {
			content = append(content, key)
		}
	}
	sort.Strings(scalars)
	sort.Strings(content)
	budget := summaryBudget - summaryTail
	share := maxValueShare
	if len(scalars) > 0 {
		share = min(max(budget/2/len(scalars)-lineOverhead, minValueShare), maxValueShare)
	}
	var b strings.Builder
	hidden := 0
	cutTarget := false
	line := func(key string, raw json.RawMessage, limit int, whole bool) {
		name, _ := fit(key, keyShare)
		value, cut := shown(raw, limit)
		cutTarget = cutTarget || (whole && cut > 0)
		text := name + ": " + value
		if cut > 0 {
			text += fmt.Sprintf("…(+%d bytes)", cut)
		}
		text += "\n"
		if b.Len()+len(text) > budget {
			hidden += len(raw)
			return
		}
		b.WriteString(text)
	}
	for _, key := range scalars {
		line(key, object[key], share, true)
	}
	for i, key := range content {
		left := budget - b.Len()
		line(key, object[key], max(left/(len(content)-i)-keyShare-lineOverhead, minValueShare), false)
	}
	if cutTarget {
		return "", false
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "(%d more bytes of arguments not shown)\n", hidden)
	}
	b.WriteString("args sha256: " + hash[:8])
	return b.String(), true
}

func isScalar(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] != '{' && t[0] != '['
}

func shown(raw json.RawMessage, limit int) (string, int) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return fit("?", limit)
	}
	if text, ok := v.(string); ok {
		return fit(text, limit)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return fit("?", limit)
	}
	text := string(out)
	cut := max(len(text)-limit, 0)
	text = text[:len(text)-cut]
	if !isScalar(raw) {
		text = strconv.QuoteToGraphic(text)
	}
	return text, cut
}

func fit(text string, limit int) (string, int) {
	var b strings.Builder
	b.WriteByte('"')
	used := 0
	for _, r := range text {
		piece := strconv.QuoteToGraphic(string(r))
		piece = piece[1 : len(piece)-1]
		if b.Len()-1+len(piece) > limit {
			break
		}
		b.WriteString(piece)
		used += utf8.RuneLen(r)
	}
	b.WriteByte('"')
	return b.String(), len(text) - used
}
