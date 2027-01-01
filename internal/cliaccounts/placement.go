package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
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
	t := p.s.attachedTurn(ctx, row)
	if !row.ended() && p.s.clock().UnixMilli() >= row.deadlineAt {
		t.end(ctx, nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")})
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
	if row.replaceable() {
		return s.claimStoppedSlot(ctx, row)
	}
	if _, err := s.endNodeTurn(ctx, row.execution, nodeEnd{kind: "stopped", status: cliworker.StatusStopped}); err != nil {
		return err
	}
	if row.endKind.String != "done" {
		s.sendStop(ctx, row)
	}
	return nil
}

func (s *Service) startOnNode(ctx context.Context, p conversations.Principal, c choice, id string, spec cliworker.TurnSpec, resumed bool) (Turn, bool, error) {
	remote, acct, err := nodeLogins{s: s, node: c.row.node}.remote(ctx, p.User)
	if errors.Is(err, errNoNode) {
		return nil, false, errNodeGone
	}
	if err != nil {
		return nil, false, err
	}
	health, err := remote.NodeHealth(ctx)
	if err != nil {
		if errors.Is(err, cliworker.ErrBadReply) {
			return nil, false, errNodeRefused
		}
		return nil, false, offline(err)
	}
	if spec.Permissions == cliworker.AllowAll && s.nodeAsksAlways(c.row.node) {
		return nil, false, cliworker.ErrAsksAlways
	}
	endSending := s.beginSending(executionOf(id, nextAttempt(c)))
	defer endSending()
	row, err := s.insertNodeTurn(ctx, p, c, id, health.Boot, spec.Model)
	if err != nil {
		return nil, false, err
	}
	if s.beforeNodeSend != nil {
		s.beforeNodeSend()
	}
	if s.isStopped(id) || s.isStopped(segmentSuffix.ReplaceAllString(id, "")) || resumed && !s.ownerHolds(ctx, p) {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "stopped", status: cliworker.StatusStopped})
		return nil, false, errTurnStopped
	}
	ttl := row.deadlineAt - s.clock().UnixMilli()
	if ttl <= 0 {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")})
		return nil, false, errNodeRefused
	}
	token, err := s.nodeToolsTokenFor(row, acct.Identity)
	if err != nil {
		slog.ErrorContext(ctx, "cli turn: a token for a computer's turn was not made", "turn", row.execution, "err", err)
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed})
		return nil, false, errNodeRefused
	}
	start := cliworker.NodeTurnSpec{
		ID: row.wire(), User: p.User, Identity: acct.Identity, CLI: spec.CLI, Slot: spec.Slot, Model: spec.Model, Conversation: p.Conversation,
		Session: spec.Session, FallbackSession: fallbackFor(row), Resume: spec.Resume, Prompt: spec.Prompt, FreshPrompt: spec.FreshPrompt, Permissions: spec.Permissions, Effort: spec.Effort,
		TTLMillis: ttl, ToolsToken: token,
	}
	ok, err := s.dispatchable(ctx, row)
	if err != nil {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed})
		return nil, false, fmt.Errorf("%w: %w", errNodeRow, err)
	}
	if !ok {
		return nil, false, errNodeGone
	}
	if start.Effort, err = s.conversationEffort(ctx, p.Conversation, spec.CLI); err != nil {
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed})
		return nil, false, fmt.Errorf("%w: %w", errNodeRow, err)
	}
	attached, err := remote.StartNodeTurn(ctx, start)
	if err == nil && attached {
		err = fmt.Errorf("%w: a new turn was already running", cliworker.ErrBadReply)
	}
	if err != nil {
		unknown := errors.Is(err, cliworker.ErrUnreachable) || errors.Is(err, cliworker.ErrBadReply)
		if _, endErr := s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed, unknown: unknown}); endErr != nil {
			slog.ErrorContext(ctx, "cli turn: ending a computer's turn that did not start", "turn", row.execution, "err", endErr)
		}
		if errors.Is(err, cliworker.ErrStopped) {
			return nil, false, errTurnStopped
		}
		shown := offline(err)
		if errors.Is(err, cliworker.ErrBadReply) {
			shown = errNodeRefused
		}
		if unknown {
			shown = unknownStart{shown}
		}
		return nil, false, shown
	}
	if after, herr := remote.NodeHealth(ctx); herr == nil && after.Boot != health.Boot {
		slog.WarnContext(ctx, "cli turn: a computer restarted while a turn was starting", "turn", row.execution)
		_, _ = s.endNodeTurn(context.WithoutCancel(ctx), row.execution, nodeEnd{kind: "failed_start", status: cliworker.StatusFailed, unknown: true})
		_, _ = s.stopOn(context.WithoutCancel(ctx), remote, acct, row)
		return nil, false, unknownStart{errNodeRefused}
	}
	return s.newNodeTurn(row, spec.Session), false, nil
}

func (s *Service) Questions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, error) {
	asked, _, err := s.QuestionsRead(ctx, user, conversation)
	return asked, err
}

func (s *Service) QuestionsRead(ctx context.Context, user, conversation int64) (asked []cliworker.PermissionRequest, whole bool, err error) {
	mine, err := s.serverQuestions(ctx, user, conversation)
	if err != nil {
		return nil, false, err
	}
	chat, err := s.toolQuestions(ctx, user, conversation)
	if err != nil {
		return nil, false, err
	}
	asked, whole, err = s.workerQuestions(ctx, user, conversation)
	if err != nil && len(mine) == 0 && len(chat) == 0 {
		return nil, false, err
	}
	return append(append(asked, mine...), chat...), whole, nil
}

func (s *Service) RunningChats(ctx context.Context, user int64) ([]int64, error) {
	known, err := s.workersTurns(ctx)
	if err != nil {
		return nil, err
	}
	var chats []int64
	for _, t := range known {
		if t.User == user && !t.Over && t.Conversation != 0 {
			chats = append(chats, t.Conversation)
		}
	}
	return chats, nil
}

func withoutServerIDs(list []cliworker.PermissionRequest, ownWorker bool) []cliworker.PermissionRequest {
	list = slices.DeleteFunc(list, func(q cliworker.PermissionRequest) bool { return isApprovalID(q.ID) || toolapproval.IsID(q.ID) })
	for i := range list {
		list[i].Class = ""
		if !ownWorker {
			list[i].ExpiresAt = nil
		}
		list[i].InputCut = cliworker.InputWasCut(list[i].Input)
	}
	return list
}

func (s *Service) workerQuestions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, bool, error) {
	if s.worker == nil {
		return nil, true, nil
	}
	open, err := s.openNodeTurns(ctx, user, conversation)
	if err != nil {
		return nil, false, err
	}
	type reply struct {
		questions []cliworker.PermissionRequest
		whole     bool
	}
	replies := make([]reply, len(open))
	var wg sync.WaitGroup
	for i, row := range open {
		wg.Go(func() {
			replies[i].questions, replies[i].whole = s.nodeQuestions(ctx, user, conversation, row)
		})
	}
	asked, err := s.worker.Permissions(ctx, user, conversation)
	wg.Wait()
	if err != nil && len(open) == 0 {
		return nil, false, err
	}
	whole := err == nil
	asked = withoutServerIDs(asked, true)
	known := map[string]bool{}
	for _, q := range asked {
		known[q.ID] = true
	}
	for i, row := range open {
		whole = whole && replies[i].whole
		for _, q := range replies[i].questions {
			if q.Turn == row.wire() && !known[q.ID] {
				known[q.ID] = true
				asked = append(asked, q)
			}
		}
	}
	return asked, whole, nil
}

func (s *Service) nodeQuestions(ctx context.Context, user, conversation int64, row nodeRow) ([]cliworker.PermissionRequest, bool) {
	remote, acct, err := nodeLogins{s: s, node: row.node}.remote(ctx, user)
	if err != nil {
		return nil, false
	}
	if ok, err := s.dispatchReadable(ctx, row.execution); err != nil || !ok {
		return nil, err == nil
	}
	window, cancel := context.WithTimeout(ctx, nodeQuestionWindow)
	defer cancel()
	theirs, err := remote.NodePermissions(window, acct, conversation)
	if err != nil {
		slog.WarnContext(ctx, "cli turn: a computer's questions could not be read", "node", row.node, "err", err)
		return nil, false
	}
	return withoutServerIDs(theirs, false), true
}

func (s *Service) Answer(ctx context.Context, user, conversation int64, id string, allow bool) error {
	if isApprovalID(id) {
		return s.answerApproval(ctx, user, conversation, id, allow)
	}
	if toolapproval.IsID(id) {
		return s.answerToolApproval(ctx, user, conversation, id, allow)
	}
	if s.worker == nil {
		return cliworker.ErrNoPermission
	}
	err := s.answerOnServer(ctx, user, conversation, id, allow)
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
		if ok, derr := s.dispatchable(ctx, row); derr != nil || !ok {
			continue
		}
		asked, aerr := remote.NodePermissions(ctx, acct, conversation)
		if aerr == nil {
			if !slices.ContainsFunc(asked, func(q cliworker.PermissionRequest) bool { return q.ID == id && q.Turn == row.wire() }) {
				continue
			}
			if s.beforeNodeAnswer != nil {
				s.beforeNodeAnswer()
			}
			if ok, derr := s.dispatchable(ctx, row); derr != nil || !ok {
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

func (s *Service) runsOnComputer(ctx context.Context, p conversations.Principal, req turnRequest, id string) bool {
	if s.worker == nil {
		return false
	}
	if _, found, err := s.nodeRowOf(ctx, p.User, id); err != nil || found {
		return found
	}
	d, err := s.turnDecision(ctx, p, req)
	return err == nil && d.refusal == "" && d.c.shared == nil && d.c.row.node != 0
}

func (s *Service) computerHas(ctx context.Context, user, node int64, cli cliworker.CLI) bool {
	if !s.nodeOnline(node) {
		return true
	}
	has, err := nodeLogins{s: s, node: node}.available(ctx, user, cli)
	return err != nil || has
}

var errNoReplacement = errors.New("the turn cannot be replaced")

const interruptedNote = "Your previous turn was interrupted by a restart, so some of its steps may already have run: " +
	"check before you repeat anything. Continue the task:\n\n"

func lostRow(t Turn) (nodeRow, bool) {
	nt, ok := t.(*nodeTurn)
	if !ok || !nt.row.replaceable() {
		return nodeRow{}, false
	}
	return nt.row, true
}

func (s *Service) claimStoppedSlot(ctx context.Context, lost nodeRow) error {
	next := executionOf(lost.turnID, lost.attempt+1)
	_, err := s.db.ExecContext(ctx, `INSERT INTO node_turns (execution, turn_id, attempt, node_boot, node_id, user_id, workspace_id, conversation_id, account_id, generation,
		cli, slot, started_at, deadline_at, tools_nonce, model)
		SELECT ?, turn_id, attempt + 1, node_boot, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, ?, deadline_at, ?, model
		FROM node_turns WHERE execution = ? AND end_kind = 'lost' AND node_boot <> ''`, next, s.clock().UnixMilli(), newBoot(), lost.execution)
	if err != nil {
		if latest, found, lerr := s.nodeRowOf(ctx, lost.user, lost.turnID); lerr == nil && found && latest.execution != lost.execution {
			return s.stopNodeRow(ctx, latest)
		}
		slog.WarnContext(ctx, "cli turn: a stopped, lost turn could not be recorded as stopped", "turn", lost.turnID, "err", err)
		return err
	}
	_, err = s.endNodeTurn(ctx, next, nodeEnd{kind: "stopped", status: cliworker.StatusStopped})
	return err
}

func (s *Service) replaceLost(ctx context.Context, p conversations.Principal, req turnRequest, lost nodeRow) (Turn, error) {
	id := lost.turnID
	if s.isStopped(id) || s.isStopped(segmentSuffix.ReplaceAllString(id, "")) {
		return nil, errors.Join(s.claimStoppedSlot(ctx, lost), errTurnStopped)
	}
	if s.clock().UnixMilli() >= lost.deadlineAt {
		return nil, errNoReplacement
	}
	acct, ok, err := s.load(ctx, p.User, lost.ref())
	if err != nil {
		return nil, err
	}
	if !ok || acct.pin() != lost.pin() || acct.node != lost.node || acct.state != Connected {
		return nil, errNoReplacement
	}
	req.Replay = true
	var since time.Time
	budget := s.nodeBudget(ctx, lost.node)
	for {
		t, err := s.start(ctx, p, req, id, choice{row: acct, replaces: &lost}, interruptedNote)
		if err == nil {
			return t, nil
		}
		if errors.Is(err, ErrNodeOffline) {
			now := s.clock()
			if since.IsZero() {
				since = now
			}
			if now.Sub(since) < budget && now.UnixMilli() < lost.deadlineAt {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(s.poll):
				}
				continue
			}
		}
		if next, found, ferr := s.placed().FindTurn(ctx, p.User, id, false); ferr == nil && found {
			if nt, ok := next.(*nodeTurn); ok && nt.row.attempt > lost.attempt {
				return next, nil
			}
		}
		return nil, err
	}
}
