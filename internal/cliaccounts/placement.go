package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

type placementWorker struct{ s *Service }

func (s *Service) placed() placementWorker { return placementWorker{s} }

var segmentSuffix = regexp.MustCompile(`-s\d+$`)

func (p placementWorker) FindTurn(ctx context.Context, user int64, id string, serverOK bool) (Turn, bool, error) {
	row, found, err := p.s.nodeRowOf(ctx, user, id)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", errNodeRow, err)
	}
	if !found {
		if !serverOK {
			return nil, false, nil
		}
		return p.s.worker.FindTurn(user, id)
	}
	t := p.s.newNodeTurn(row, "")
	switch {
	case row.ended():
	case p.s.clock().UnixMilli() >= row.deadlineAt:
		t.end(ctx, nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")})
	case !p.s.nodeOnline(row.node):
		return nil, false, ErrNodeOffline
	}
	return t, true, nil
}

func (p placementWorker) StopTurn(ctx context.Context, user int64, id string) error {
	row, found, err := p.s.nodeRowOf(ctx, user, id)
	if err != nil {
		return fmt.Errorf("%w: %w", errNodeRow, err)
	}
	if !found {
		return p.s.worker.StopTurn(user, id)
	}
	return p.s.stopNodeRow(ctx, row)
}

func (s *Service) stopNodeRow(ctx context.Context, row nodeRow) error {
	if _, err := s.endNodeTurn(ctx, row.execution, nodeEnd{kind: "stopped", status: cliworker.StatusStopped}); err != nil {
		return err
	}
	if row.endKind.String != "done" {
		s.sendStop(ctx, row)
	}
	return nil
}

func (s *Service) startOnNode(ctx context.Context, p conversations.Principal, c choice, id string, spec cliworker.TurnSpec) (Turn, bool, error) {
	remote, acct, err := nodeLogins{s: s, node: c.row.node}.remote(ctx, p.User)
	if errors.Is(err, errNoNode) {
		return nil, false, errNodeGone
	}
	if err != nil {
		return nil, false, err
	}
	row, err := s.insertNodeTurn(ctx, p, c, id)
	if err != nil {
		return nil, false, err
	}
	if s.beforeNodeSend != nil {
		s.beforeNodeSend()
	}
	if s.isStopped(id) || s.isStopped(segmentSuffix.ReplaceAllString(id, "")) {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), id, nodeEnd{kind: "stopped", status: cliworker.StatusStopped})
		return nil, false, errTurnStopped
	}
	if now, err := s.nodeRowByExecution(ctx, id); err != nil || now.ended() {
		return nil, false, errNodeGone
	}
	ttl := row.deadlineAt - s.clock().UnixMilli()
	if ttl <= 0 {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), id, nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")})
		return nil, false, errNodeRefused
	}
	start := cliworker.NodeTurnSpec{
		ID: id, User: p.User, Identity: acct.Identity, CLI: spec.CLI, Slot: spec.Slot, Model: spec.Model, Conversation: p.Conversation,
		Session: spec.Session, Resume: spec.Resume, Prompt: spec.Prompt, FreshPrompt: spec.FreshPrompt, Permissions: spec.Permissions,
		TTLMillis: ttl,
	}
	attached, err := remote.StartNodeTurn(ctx, start)
	if err == nil && attached {
		err = fmt.Errorf("%w: a new turn was already running", cliworker.ErrBadReply)
	}
	if err != nil {
		unknown := errors.Is(err, cliworker.ErrUnreachable) || errors.Is(err, cliworker.ErrBadReply)
		if _, endErr := s.endNodeTurn(context.WithoutCancel(ctx), id, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed, unknown: unknown}); endErr != nil {
			slog.ErrorContext(ctx, "cli turn: ending a computer's turn that did not start", "turn", id, "err", endErr)
		}
		if errors.Is(err, cliworker.ErrBadReply) {
			return nil, false, errNodeRefused
		}
		return nil, false, offline(err)
	}
	return s.newNodeTurn(row, spec.Session), false, nil
}

func (s *Service) Questions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, error) {
	if s.worker == nil {
		return nil, nil
	}
	open, nodeErr := s.openNodeTurns(ctx, user, conversation)
	asked, err := s.worker.Permissions(ctx, user, conversation)
	if err != nil && (nodeErr != nil || len(open) == 0) {
		return nil, err
	}
	if nodeErr != nil {
		return nil, nodeErr
	}
	known := map[string]bool{}
	for _, q := range asked {
		known[q.ID] = true
	}
	for _, row := range open {
		remote, acct, err := nodeLogins{s: s, node: row.node}.remote(ctx, user)
		if err != nil {
			continue
		}
		theirs, err := remote.NodePermissions(ctx, acct, conversation)
		if err != nil {
			slog.WarnContext(ctx, "cli turn: a computer's questions could not be read", "node", row.node, "err", err)
			continue
		}
		for _, q := range theirs {
			if q.Turn == row.execution && !known[q.ID] {
				known[q.ID] = true
				asked = append(asked, q)
			}
		}
	}
	return asked, nil
}

func (s *Service) Answer(ctx context.Context, user, conversation int64, id string, allow bool) error {
	if s.worker == nil {
		return cliworker.ErrNoPermission
	}
	err := s.worker.Answer(ctx, user, conversation, id, allow)
	if err == nil {
		return nil
	}
	open, nerr := s.openNodeTurns(ctx, user, conversation)
	if nerr != nil {
		return nerr
	}
	for _, row := range open {
		remote, acct, rerr := nodeLogins{s: s, node: row.node}.remote(ctx, user)
		if rerr != nil {
			if errors.Is(err, cliworker.ErrNoPermission) && !errors.Is(rerr, errNoNode) {
				err = rerr
			}
			continue
		}
		asked, aerr := remote.NodePermissions(ctx, acct, conversation)
		if aerr == nil {
			if !slices.ContainsFunc(asked, func(q cliworker.PermissionRequest) bool { return q.ID == id && q.Turn == row.execution }) {
				continue
			}
			if now, rerr := s.nodeRowByExecution(ctx, row.execution); rerr != nil || now.ended() {
				continue
			}
			aerr = remote.NodeAnswer(ctx, acct, conversation, id, allow)
		}
		if aerr = offline(aerr); aerr == nil {
			return nil
		}
		if !errors.Is(aerr, cliworker.ErrNoPermission) && errors.Is(err, cliworker.ErrNoPermission) {
			err = aerr
		}
	}
	return err
}

func (s *Service) runsOnComputer(ctx context.Context, p conversations.Principal, cli cliworker.CLI, id string) bool {
	if s.worker == nil {
		return false
	}
	if _, found, err := s.nodeRowOf(ctx, p.User, id); err != nil || found {
		return found
	}
	d, err := s.decide(ctx, p, cli)
	return err == nil && d.refusal == "" && d.c.shared == nil && d.c.row.node != 0
}

func (s *Service) computerHas(ctx context.Context, user, node int64, cli cliworker.CLI) bool {
	if !s.nodeOnline(node) {
		return true
	}
	has, err := nodeLogins{s: s, node: node}.available(ctx, user, cli)
	return err != nil || has
}
