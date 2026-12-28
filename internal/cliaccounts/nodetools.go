package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/agenttools"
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

type SpaceGate func(ctx context.Context, c agenttools.Caller, space int64) error

func (s *Service) SetNodeSpaceGate(g SpaceGate) { s.nodeSpaceGate = g }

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

var errNodeUnknownTool = &agenttools.Refusal{Status: http.StatusNotFound, Message: "unknown tool"}

type nodeAdmission struct {
	permissions string
	caller      agenttools.Caller
}

const (
	nodeAdmissionClaims = ` AND t.node_id = ? AND t.tools_nonce = ? AND t.deadline_at = ?
	AND t.user_id = ? AND t.workspace_id = ? AND t.conversation_id = ?
	AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.user_id AND u.cli_identity = ?)`
	nodeAdmissionQuery = `SELECT c.cli_permissions ` + dispatchFrom + nodeAdmissionClaims
)

func (s *Service) admitNodeCall(ctx context.Context, q conversations.Querier, c nodeToolsClaims, now int64) (nodeAdmission, error) {
	var a nodeAdmission
	err := q.QueryRowContext(ctx, nodeAdmissionQuery, c.Execution, now, c.Node, c.Nonce, c.Deadline,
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

func (s *Service) admitNodeRead(ctx context.Context, c nodeToolsClaims, now int64) (nodeAdmission, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nodeAdmission{}, err
	}
	a, err := s.admitNodeCall(ctx, tx, c, now)
	_ = tx.Rollback()
	if err != nil {
		return a, err
	}
	if a.permissions == "allow_all" && (s.nodeAsksAlways(c.Node) || s.allowAllCapped(ctx, c.Workspace)) {
		a.permissions = "ask"
	}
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
	if c.Execution != "" && c.Node == node && !ok {
		s.endRefusedCall(ctx, c, errToolsToken)
	}
	if !ok || c.Node != node {
		return nil, errNodeToolsRefused
	}
	if _, err := s.admitNodeCall(ctx, s.db, c, s.clock().UnixMilli()); err != nil {
		s.endRefusedCall(ctx, c, err)
		return nil, errNodeToolsRefused
	}
	admit := func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		def, ok := agenttools.ComputerTool(name)
		if !ok {
			return agenttools.Caller{}, errNodeUnknownTool
		}
		mandatory, err := agenttools.AdmitToolClassAsking(ctx, s.policy, c.Workspace, c.User, def.Class, def.NoApproval)
		if err != nil {
			return agenttools.Caller{}, err
		}
		approval := agenttools.ApprovalOf(ctx)
		if !mandatory && (def.ReadOnly || approval == "") {
			a, err := s.admitNodeRead(ctx, c, s.clock().UnixMilli())
			if err != nil {
				s.endRefusedCall(ctx, c, err)
				return agenttools.Caller{}, err
			}
			if def.ReadOnly {
				return a.caller, nil
			}
			if a.permissions == "allow_all" {
				a.caller.Last = &changeCheck{s: s, c: c}
				return a.caller, nil
			}
		}
		return s.admitChange(ctx, c, name, args, approval, mandatory)
	}
	return func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		caller, err := admit(ctx, name, args)
		caller.Computer = node
		return caller, err
	}, nil
}
