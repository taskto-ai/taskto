package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

const nodeStopWait = 10 * time.Second

const nodeWaitBudget = 11 * time.Minute

const nodeGraceSlack = time.Minute

func (s *Service) nodeBudget(ctx context.Context, node int64) time.Duration {
	var seconds sql.NullInt64
	if s.db.QueryRowContext(ctx, `SELECT grace_seconds FROM nodes WHERE id = ?`, node).Scan(&seconds) != nil || !seconds.Valid {
		return nodeWaitBudget
	}
	grace := time.Duration(max(60, min(seconds.Int64, 1800))) * time.Second
	return max(nodeWaitBudget, grace+nodeGraceSlack)
}

type nodeTurn struct {
	s     *Service
	row   nodeRow
	guard *cliworker.NodeEventGuard
	wire  int

	endErr error
}

func (s *Service) newNodeTurn(row nodeRow, session string) *nodeTurn {
	return &nodeTurn{s: s, row: row, guard: cliworker.NewNodeEventGuard(row.cli, session, fallbackFor(row), s.clock)}
}

func (s *Service) attachedTurn(ctx context.Context, row nodeRow) *nodeTurn {
	session, _, err := s.session(ctx, row.conversation, row.pin())
	if err != nil {
		session = ""
	}
	return s.newNodeTurn(row, session)
}

func (t *nodeTurn) Spec() cliworker.TurnSpec {
	return cliworker.TurnSpec{ID: t.row.turnID, User: t.row.user, CLI: t.row.cli, Slot: t.row.ref().slot, Model: t.row.model, Conversation: t.row.conversation}
}

func (t *nodeTurn) Over() bool { return t.row.ended() }

const (
	lostText = "your computer no longer has this turn: it may have restarted"
	backText = "your computer did not come back in time"
)

func endText(kind string) string {
	switch kind {
	case "expired":
		return "the turn ran out of time on your computer"
	case "revoked":
		return "this computer is no longer allowed to run this conversation"
	case "failed_start":
		return "the turn could not start on your computer"
	}
	return ""
}

func endedEvent(row nodeRow) cliworker.Event {
	e := cliworker.Event{Seq: row.seqBase() + cliworker.NodeMaxTurnEvents + 1, Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: endText(row.endKind.String)}
	e.ApprovalExpired = row.approvalExpired
	e.EffectsUnknown = row.startUnknown || row.lost() || row.endKind.String == "revoked" || row.endKind.String == "expired"
	if row.endKind.String == "stopped" {
		e.Status = cliworker.StatusStopped
	}
	if row.doneStatus.Valid {
		e.Status = cliworker.Status(row.doneStatus.String)
	}
	if row.doneText.Valid && row.doneText.String != "" {
		e.Text = row.doneText.String
	}
	return e
}

var errLostRace = errors.New("the turn ended another way first")

var errTurnLost = errors.New("the computer restarted and no longer has this turn")

func (t *nodeTurn) finish(ctx context.Context, e nodeEnd) error {
	ended, err := t.s.endNodeTurn(context.WithoutCancel(ctx), t.row.execution, e)
	if err != nil {
		slog.ErrorContext(ctx, "cli turn: ending a computer's turn", "turn", t.row.execution, "err", err)
		return err
	}
	if e.kind != "done" {
		t.s.sendStop(context.WithoutCancel(ctx), t.row)
	}
	if !ended {
		return errLostRace
	}
	return nil
}

func (t *nodeTurn) end(ctx context.Context, e nodeEnd) { t.endErr = t.finish(ctx, e) }

func (s *Service) sendStop(ctx context.Context, row nodeRow) {
	remote, acct, err := nodeLogins{s: s, node: row.node}.remote(ctx, row.user)
	if err != nil {
		return
	}
	_, _ = s.stopOn(ctx, remote, acct, row)
}

func (s *Service) stopOn(ctx context.Context, remote *cliworker.Remote, acct cliowner.Account, row nodeRow) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeStopWait)
	defer cancel()
	over, err := remote.StopNodeTurn(ctx, acct, row.wire())
	if err != nil {
		slog.WarnContext(ctx, "cli turn: a computer was not told to stop", "turn", row.execution, "err", err)
		return false, err
	}
	if over {
		if _, err := s.db.ExecContext(ctx, `UPDATE node_turns SET stop_confirmed_at = ? WHERE execution = ? AND ended_at IS NOT NULL AND stop_confirmed_at IS NULL`,
			s.clock().UnixMilli(), row.execution); err != nil {
			slog.WarnContext(ctx, "cli turn: noting that a computer stopped a turn", "turn", row.execution, "err", err)
		}
	}
	return over, nil
}

const minPoll = 500 * time.Millisecond

func (t *nodeTurn) outage(ctx context.Context, row nodeRow, since *time.Time) error {
	now := t.s.clock()
	if since.IsZero() {
		*since = now
	}
	if now.Sub(*since) >= t.s.nodeBudget(ctx, row.node) {
		t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: backText})
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(min(t.s.poll, max(t.cutoff(ctx, row, *since).Sub(t.s.clock()), time.Millisecond))):
		return nil
	}
}

func (t *nodeTurn) bounded(ctx context.Context, row nodeRow, since time.Time) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, max(t.cutoff(ctx, row, since).Sub(t.s.clock()), time.Millisecond))
}

func (t *nodeTurn) waitOver(ctx context.Context, row nodeRow, since time.Time) bool {
	return !since.IsZero() && t.s.clock().Sub(since) >= t.s.nodeBudget(ctx, row.node)
}

func (t *nodeTurn) cutoff(ctx context.Context, row nodeRow, since time.Time) time.Time {
	cutoff := time.UnixMilli(row.deadlineAt)
	if !since.IsZero() {
		cutoff = minTime(cutoff, since.Add(t.s.nodeBudget(ctx, row.node)))
	}
	return cutoff
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (t *nodeTurn) restarted(ctx context.Context, remote *cliworker.Remote, row nodeRow) (bool, error) {
	h, err := remote.NodeHealth(ctx)
	if err != nil {
		return false, offline(err)
	}
	if row.nodeBoot == "" || h.Boot == "" || h.Boot == row.nodeBoot {
		return false, nil
	}
	var paired string
	if err := t.s.db.QueryRowContext(ctx, `SELECT os FROM nodes WHERE id = ?`, row.node).Scan(&paired); err != nil {
		return false, err
	}
	if paired != h.OS {
		return false, nil
	}
	return h.OS == "linux" || h.OS == "windows" && h.Previous == "gone", nil
}

func (t *nodeTurn) dispatchOpen(ctx context.Context, row nodeRow) (bool, error) {
	ok, err := t.s.dispatchable(ctx, row)
	if ok || err != nil {
		return ok, err
	}
	if again, rerr := t.s.nodeRowByExecution(ctx, row.execution); rerr == nil && !again.ended() {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(minPoll):
		}
	}
	return false, nil
}

func (t *nodeTurn) Wait(ctx context.Context, after int) ([]cliworker.Event, bool, error) {
	var down time.Time
	for {
		row, err := t.s.nodeRowByExecution(ctx, t.row.execution)
		if err != nil {
			return nil, false, err
		}
		t.row = row
		if row.ended() {
			if row.replaceable() {
				return nil, false, errTurnLost
			}
			return []cliworker.Event{endedEvent(row)}, true, nil
		}
		if err, t.endErr = t.endErr, nil; err != nil {
			return nil, false, err
		}
		if t.s.clock().UnixMilli() >= row.deadlineAt {
			t.end(ctx, nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")})
			continue
		}
		if t.waitOver(ctx, row, down) {
			t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: backText})
			continue
		}
		if ok, err := t.dispatchOpen(ctx, row); err != nil {
			return nil, false, err
		} else if !ok {
			continue
		}
		remote, acct, err := nodeLogins{s: t.s, node: row.node}.remote(ctx, row.user)
		if errors.Is(err, errNoNode) {
			t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: endText("revoked")})
			continue
		}
		if errors.Is(err, ErrNodeOffline) {
			if err := t.outage(ctx, row, &down); err != nil {
				return nil, false, err
			}
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if ok, err := t.dispatchOpen(ctx, row); err != nil {
			return nil, false, err
		} else if !ok {
			continue
		}
		base := row.seqBase()
		started, from := time.Now(), max(after-base, t.wire, 0)
		sending := t.s.isSending(row.execution)
		rctx, release := t.bounded(ctx, row, down)
		events, done, upTo, err := remote.NodeEventsUpTo(rctx, acct, row.wire(), from, t.guard)
		release()
		switch {
		case err == nil:
			if t.waitOver(ctx, row, down) {
				continue
			}
			down = time.Time{}
			if t.s.afterNodePage != nil {
				t.s.afterNodePage(done)
			}
			if again, rerr := t.s.nodeRowByExecution(ctx, row.execution); rerr != nil || again.ended() {
				continue
			}
			if t.s.clock().UnixMilli() >= row.deadlineAt {
				continue
			}
			if t.s.afterReread != nil {
				t.s.afterReread(done)
			}
			if done {
				ok, cerr := t.complete(ctx, events)
				if cerr != nil {
					return nil, false, cerr
				}
				if !ok {
					continue
				}
			}
			t.wire = max(t.wire, upTo)
			for i := range events {
				events[i].Seq += base
			}
			if len(events) > 0 || done {
				return events, done, nil
			}
			if wait := minPoll - time.Since(started); wait > 0 && upTo <= from {
				select {
				case <-ctx.Done():
					return nil, false, ctx.Err()
				case <-time.After(wait):
				}
			}
		case ctx.Err() != nil:
			return nil, false, ctx.Err()
		case errors.Is(err, cliworker.ErrNotFound) && sending:
			select {
			case <-ctx.Done():
				return nil, false, ctx.Err()
			case <-time.After(minPoll):
			}
		case errors.Is(err, cliworker.ErrNotFound):
			hctx, release := t.bounded(ctx, row, down)
			lost, herr := t.restarted(hctx, remote, row)
			release()
			if t.waitOver(ctx, row, down) {
				t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: backText})
				continue
			}
			switch {
			case errors.Is(herr, ErrNodeOffline):
				if err := t.outage(ctx, row, &down); err != nil {
					return nil, false, err
				}
			case herr == nil && lost:
				t.end(ctx, nodeEnd{kind: "lost", status: cliworker.StatusFailed, text: lostText})
			default:
				t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: lostText})
			}
		case errors.Is(err, cliworker.ErrBadReply), errors.Is(err, cliworker.ErrTurnTooLarge):
			slog.WarnContext(ctx, "cli turn: a computer sent a reply the server does not accept", "turn", row.execution, "err", err)
			t.refuse(ctx)
		default:
			err = offline(err)
			if !errors.Is(err, ErrNodeOffline) {
				return nil, false, err
			}
			if err := t.outage(ctx, row, &down); err != nil {
				return nil, false, err
			}
		}
	}
}

func (t *nodeTurn) complete(ctx context.Context, events []cliworker.Event) (bool, error) {
	last := events[len(events)-1]
	err := t.finish(ctx, nodeEnd{kind: "done", status: last.Status, text: last.Text, approvalExpired: last.ApprovalExpired})
	if errors.Is(err, errLostRace) {
		return false, nil
	}
	return err == nil, err
}

func (t *nodeTurn) refuse(ctx context.Context) {
	t.end(ctx, nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: "the computer sent something the server does not accept"})
}

func syntheticEnd(t Turn) bool {
	nt, ok := t.(*nodeTurn)
	return ok && nt.row.ended() && nt.row.endKind.String != "done"
}
