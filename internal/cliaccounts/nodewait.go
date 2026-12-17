package cliaccounts

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

const waitingComputer = "waiting for your Windows computer to reconnect"

type waitPlacement struct {
	os                   string
	nodeEpoch, userEpoch int64
}

func (s *Service) waitPlacement(ctx context.Context, p conversations.Principal, c choice) (waitPlacement, error) {
	var at waitPlacement
	err := s.db.QueryRowContext(ctx, `SELECT n.os, n.loss_epoch, u.node_loss_epoch
		FROM node_turn_admissible t
		JOIN nodes n ON n.id=t.node_id
		JOIN users u ON u.id=t.user_id
		JOIN memberships m ON m.workspace_id=t.workspace_id AND m.user_id=t.user_id
		JOIN workspaces w ON w.id=t.workspace_id AND w.nodes='allowed'
		JOIN cli_accounts a ON a.node_id=t.node_id AND a.user_id=t.user_id
		WHERE t.node_id=? AND t.user_id=? AND t.workspace_id=? AND t.conversation_id=?
		  AND a.id=? AND a.generation=? AND a.state='connected' AND a.cli=? AND a.slot=?`,
		c.row.node, p.User, p.Workspace, p.Conversation, c.row.id, c.row.generation, c.cli(), c.row.ref.number()).Scan(&at.os, &at.nodeEpoch, &at.userEpoch)
	return at, err
}

func (s *Service) waitForComputer(ctx context.Context, out *eventWriter, p conversations.Principal, req turnRequest, id string, c choice) error {
	if c.row.node == 0 || s.nodeOnline(c.row.node) {
		return nil
	}
	at, err := s.waitPlacement(ctx, p, c)
	if err != nil {
		return errNodeGone
	}
	if at.os != "windows" {
		return nil
	}
	budget := s.nodeBudget(ctx, c.row.node)
	until := s.clock().Add(budget)
	ctx, end := context.WithTimeout(ctx, budget)
	defer end()
	if s.isStopped(id) || !out.write(cliworker.Event{Type: cliworker.EventNotice, Code: cliworker.NoticeNodeReconnecting, Text: waitingComputer}) {
		return errTurnStopped
	}
	for {
		if s.isStopped(id) {
			return errTurnStopped
		}
		left := until.Sub(s.clock())
		if left <= 0 || ctx.Err() != nil {
			return ErrNodeOffline
		}
		current, err := s.waitPlacement(ctx, p, c)
		if err != nil || current != at {
			return errNodeGone
		}
		if s.nodeOnline(c.row.node) {
			if err := s.checkReturningComputer(ctx, p, req, c); err != nil {
				return err
			}
			if s.isStopped(id) {
				return errTurnStopped
			}
			current, err = s.waitPlacement(ctx, p, c)
			if err != nil || current != at || !s.stillActive(ctx, p) {
				return errNodeGone
			}
			if !s.clock().Before(until) || ctx.Err() != nil || !s.nodeOnline(c.row.node) {
				return ErrNodeOffline
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ErrNodeOffline
		case <-s.closing:
			return errTurnStopped
		case <-time.After(min(s.poll, left)):
		}
	}
}

func (s *Service) checkReturningComputer(ctx context.Context, p conversations.Principal, req turnRequest, c choice) error {
	next, err := s.turnDecision(ctx, p, req)
	if err != nil || next.login || next.refusal != "" || next.c.row.pin() != c.row.pin() || next.c.row.node != c.row.node {
		return errNodeRefused
	}
	remote, _, err := nodeLogins{s: s, node: c.row.node}.remote(ctx, p.User)
	if err != nil {
		return ErrNodeOffline
	}
	h, err := remote.NodeHealth(ctx)
	if errors.Is(err, cliworker.ErrUnreachable) {
		return ErrNodeOffline
	}
	if err != nil || h.OS != "windows" || !h.CLIs[c.cli()].Found {
		return errNodeRefused
	}
	if err := s.modelUnchanged(ctx, p, *req.ModelRevision); err != nil {
		return errNodeRefused
	}
	return nil
}
