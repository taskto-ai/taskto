package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	nodeToolsPrefix  = "ttn1."
	nodeToolsPurpose = "node-tools-token"
)

type nodeToolsClaims struct {
	Node         int64  `json:"d"`
	Execution    string `json:"x"`
	User         int64  `json:"u"`
	Workspace    int64  `json:"w"`
	Conversation int64  `json:"c"`
	Identity     string `json:"i"`
	Nonce        string `json:"n"`
	Deadline     int64  `json:"e"`
}

func (s *Service) SetNodeTools(key *serverkey.Key) { s.nodeKey = key }

func (s *Service) MintsNodeTools() bool { return s.nodeKey != nil }

func (s *Service) nodeToolsTokenFor(row nodeRow, identity string) (string, error) {
	if s.nodeKey == nil {
		return "", nil
	}
	if s.mintNodeTools != nil {
		return s.mintNodeTools(row, identity)
	}
	if row.nonce == "" || identity == "" {
		return "", errors.New("a turn's token needs its nonce and its owner's identity")
	}
	return sealToken(s.nodeKey, nodeToolsPrefix, nodeToolsPurpose, nodeToolsClaims{
		Node: row.node, Execution: row.execution, User: row.user, Workspace: row.workspace, Conversation: row.conversation,
		Identity: identity, Nonce: row.nonce, Deadline: row.deadlineAt,
	})
}

func (s *Service) readNodeToolsToken(token string) (nodeToolsClaims, bool) {
	var c nodeToolsClaims
	if !openToken(s.nodeKey, nodeToolsPrefix, nodeToolsPurpose, token, &c) {
		return c, false
	}
	return c, s.clock().UnixMilli() < c.Deadline
}

var errNodeToolsRefused = errors.New("a computer's tools token is not accepted")

var errNodeApproval = &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeToolApproval,
	Message: "this tool changes something, and a change made from a computer's turn waits for its owner's approval, which isn't available yet"}

var errNodeUnknownTool = &agenttools.Refusal{Status: http.StatusNotFound, Message: "unknown tool"}

type nodeAdmission struct {
	permissions string
	caller      agenttools.Caller
}

const nodeAdmissionQuery = `SELECT c.cli_permissions ` + dispatchFrom + `
	AND t.node_id = ? AND t.tools_nonce = ? AND t.deadline_at = ?
	AND t.user_id = ? AND t.workspace_id = ? AND t.conversation_id = ?
	AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.user_id AND u.cli_identity = ?)`

func (s *Service) admitNodeCall(ctx context.Context, q conversations.Querier, c nodeToolsClaims) (nodeAdmission, error) {
	var a nodeAdmission
	err := q.QueryRowContext(ctx, nodeAdmissionQuery, c.Execution, s.clock().UnixMilli(), c.Node, c.Nonce, c.Deadline,
		c.User, c.Workspace, c.Conversation, c.Identity).Scan(&a.permissions)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errToolsToken
	}
	if err != nil {
		return a, fmt.Errorf("admitting a computer's tool call: %w", err)
	}
	p, err := conversations.PrincipalOf(ctx, q, c.Conversation)
	if errors.Is(err, conversations.ErrShared) {
		return a, errToolsConversation
	}
	if err != nil {
		return a, fmt.Errorf("admitting a computer's tool call: %w", err)
	}
	a.caller = agenttools.Caller{Workspace: p.Workspace, User: p.User, Conversation: p.Conversation}
	return a, nil
}

func (s *Service) endRefusedCall(ctx context.Context, c nodeToolsClaims, refusal error) {
	if errors.Is(refusal, errToolsToken) {
		_, _ = s.dispatchable(ctx, nodeRow{execution: c.Execution, deadlineAt: c.Deadline})
	}
}

type NodeAdmit = func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error)

func (s *Service) NodeTools(ctx context.Context, node int64, token string) (NodeAdmit, error) {
	c, ok := s.readNodeToolsToken(token)
	if !ok || c.Node != node {
		return nil, errNodeToolsRefused
	}
	if _, err := s.admitNodeCall(ctx, s.db, c); err != nil {
		s.endRefusedCall(ctx, c, err)
		return nil, errNodeToolsRefused
	}
	return func(ctx context.Context, name string, _ json.RawMessage) (agenttools.Caller, error) {
		def, ok := agenttools.ComputerTool(name)
		if !ok {
			return agenttools.Caller{}, errNodeUnknownTool
		}
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return agenttools.Caller{}, err
		}
		defer func() { _ = tx.Rollback() }()
		a, err := s.admitNodeCall(ctx, tx, c)
		if err != nil {
			_ = tx.Rollback()
			s.endRefusedCall(ctx, c, err)
			return agenttools.Caller{}, err
		}
		if a.permissions != "allow_all" && !def.ReadOnly {
			return agenttools.Caller{}, errNodeApproval
		}
		return a.caller, nil
	}, nil
}
