package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

const (
	holdEvery      = 5 * time.Second
	holdFor        = budgets.ReservationTTL
	holdMissesOver = 2
	drainEvery     = 2 * time.Second
	inventoryWait  = 3 * time.Second
	countWithin    = 10 * time.Second
)

type turnHold struct {
	turn      string
	p         conversations.Principal
	reserved  *budgets.Reservation
	followers int
	watched   bool
}

func (s *Service) lockTurn(ctx context.Context, turn string) (func(), error) {
	return s.admitting.lock(ctx, turn)
}

func (s *Service) holdTurn(ctx context.Context, turn string, p conversations.Principal, reserved *budgets.Reservation) *turnHold {
	h := &turnHold{turn: turn, p: p, reserved: reserved}
	s.mu.Lock()
	before := s.holds[turn]
	s.holds[turn] = h
	provisional := s.provisional[turn]
	delete(s.provisional, turn)
	s.mu.Unlock()
	provisional.Release(ctx)
	if before != nil {
		before.reserved.Release(ctx)
	}
	return h
}

func (s *Service) holdsTurn(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holds[turn] != nil
}

func (s *Service) joinHold(ctx context.Context, p conversations.Principal, turn string, over bool) (*turnHold, error) {
	unlock, err := s.lockTurn(ctx, turn)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if !over && !s.holdsTurn(turn) {
		_, _ = s.holdRunning(context.WithoutCancel(ctx), p, turn)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.holds[turn]
	if h != nil {
		h.followers++
	}
	return h, nil
}

func (s *Service) leaveHold(h *turnHold) {
	if h == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h.followers--
}

func (s *Service) holdRunning(ctx context.Context, p conversations.Principal, turn string) (*turnHold, error) {
	reserved, err := s.reserveRunning(ctx, p, turn)
	if err != nil {
		slog.WarnContext(ctx, "cli turn: counting a turn that already runs; trying again", "turn", turn, "err", err)
		s.recount.Store(true)
		return nil, err
	}
	return s.holdTurn(ctx, turn, p, reserved), nil
}

func (s *Service) watchRunning(ctx context.Context, p conversations.Principal, turn string) {
	h, _ := s.holdRunning(ctx, p, turn)
	s.watchHold(h)
}

func (s *Service) takeHold(h *turnHold) *budgets.Reservation {
	if h == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holds[h.turn] != h {
		return nil
	}
	delete(s.holds, h.turn)
	return h.reserved
}

func (s *Service) endHold(ctx context.Context, h *turnHold) { s.takeHold(h).Release(ctx) }

func (s *Service) endSlot(h *turnHold) *budgets.Reservation {
	reserved := s.takeHold(h)
	reserved.EndTurn()
	return reserved
}

type unknownStart struct{ error }

func (u unknownStart) Unwrap() error { return u.error }

func startUnknown(err error) bool {
	var unknown unknownStart
	return errors.As(err, &unknown) || errors.Is(err, cliworker.ErrUnreachable) || errors.Is(err, cliworker.ErrBadReply) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func (s *Service) settleHold(ctx context.Context, h *turnHold, err error) {
	if startUnknown(err) {
		s.watchHold(h)
		return
	}
	s.endHold(ctx, h)
}

func (s *Service) watchHold(h *turnHold) {
	if h == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holds[h.turn] != h || h.watched {
		return
	}
	select {
	case <-s.closing:
		return
	default:
	}
	h.watched = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.watchUntilOver(h)
	}()
}

func (s *Service) watchHoldOf(turn string) {
	s.mu.Lock()
	h := s.holds[turn]
	s.mu.Unlock()
	s.watchHold(h)
}

func (s *Service) heldBy(h *turnHold) (held, followed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holds[h.turn] == h, h.followers > 0
}

func (s *Service) watchUntilOver(h *turnHold) {
	ctx, cancel := s.untilClosed()
	defer cancel()
	tick := time.NewTicker(s.holdEvery)
	defer tick.Stop()
	heard, missed := s.clock(), 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		held, followed := s.heldBy(h)
		if !held {
			return
		}
		if followed {
			heard, missed = s.clock(), 0
			continue
		}
		t, state := s.turnNow(ctx, h)
		switch state {
		case turnRuns:
			if isNodeTurn(t) {
				s.drain(ctx, h.p, t, 0, s.turnPin(ctx, h.p.User, t.Spec()), passed{model: t.Spec().Model})
			}
			heard, missed = s.clock(), 0
			continue
		case turnOver:
			if s.settleOver(ctx, h, t) {
				return
			}
		case turnMissing:
			if missed++; missed >= holdMissesOver {
				s.loseHold(ctx, h)
				return
			}
			continue
		}
		if s.clock().Sub(heard) > s.holdFor {
			s.loseHold(ctx, h)
			return
		}
	}
}

func (s *Service) loseHold(ctx context.Context, h *turnHold) { s.takeHold(h).Unknown(ctx) }

type turnState int

const (
	turnUnheard turnState = iota
	turnRuns
	turnOver
	turnMissing
)

func (s *Service) turnNow(ctx context.Context, h *turnHold) (Turn, turnState) {
	t, found, err := s.placed().FindTurn(ctx, h.p.User, h.turn, s.worker != nil)
	switch {
	case errors.Is(err, cliworker.ErrForgotten):
		return nil, turnMissing
	case err != nil:
		return nil, turnUnheard
	case !found:
		return nil, turnMissing
	case !t.Over():
		return t, turnRuns
	case !s.confirmedOver(ctx, t):
		return t, turnUnheard
	}
	return t, turnOver
}

func (s *Service) confirmedOver(ctx context.Context, t Turn) bool {
	n, ok := t.(*nodeTurn)
	if !ok {
		return true
	}
	var owed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM node_turns t WHERE t.execution = ? AND `+owedStop+`)`, n.row.execution).Scan(&owed)
	return err == nil && !owed
}

func (s *Service) settleOver(ctx context.Context, h *turnHold, t Turn) bool {
	if !isNodeTurn(t) && h.p.Workspace != 0 {
		res, err := usedBy(ctx, t)
		if err != nil {
			return false
		}
		if _, followed := s.heldBy(h); followed {
			return false
		}
		s.recordTokens(ctx, h.p, t, res)
	}
	s.endHold(ctx, h)
	return true
}

func usedBy(ctx context.Context, t Turn) (passed, error) {
	ctx, cancel := context.WithTimeout(ctx, statusReadWait)
	defer cancel()
	res := passed{model: t.Spec().Model}
	for seen := 0; ; {
		events, done, err := t.Wait(ctx, seen)
		if err != nil {
			return res, err
		}
		for _, e := range events {
			seen = e.Seq
			res.count(e)
		}
		if done {
			return res, nil
		}
	}
}

func (r *passed) count(e cliworker.Event) {
	if e.Type != cliworker.EventUsage {
		return
	}
	if e.Tokens != nil {
		r.tokens = r.tokens.Plus(*e.Tokens)
		r.hasUsage = true
	}
	if e.Model != "" {
		r.reported = e.Model
	}
}

type countedTurns map[string]conversations.Principal

var errAdmitting = errors.New("a request is starting or joining the turn")

func (s *Service) Counted() <-chan struct{} { return s.counted }

func (s *Service) openGate() { s.countOnce.Do(func() { close(s.counted) }) }

func (s *Service) RebuildHolds(ctx context.Context) error {
	recorded, err := s.recordedTurns(ctx)
	if err != nil {
		return err
	}
	held := s.holdAll(ctx, recorded)
	known, unheard := s.workersTurns(ctx)
	unrecorded, err := s.unrecordedTurns(ctx, recorded, known)
	if err != nil {
		return errors.Join(held, unheard, err)
	}
	held = errors.Join(held, unheard, s.holdAll(ctx, unrecorded))
	if err := ctx.Err(); err != nil {
		return err
	}
	if unheard == nil {
		s.dropProvisional(ctx, recorded, unrecorded)
	}
	s.openGate()
	return held
}

func (s *Service) holdAll(ctx context.Context, running countedTurns) error {
	var failures []error
	for turn, p := range running {
		if err := s.countRunning(ctx, p, turn); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", turn, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) countRunning(ctx context.Context, p conversations.Principal, turn string) error {
	if s.holdsTurn(turn) {
		return nil
	}
	unlock, busy := s.admitting.try(turn)
	if busy != nil {
		s.countForNow(ctx, p, turn)
		return errAdmitting
	}
	defer unlock()
	if s.holdsTurn(turn) {
		return nil
	}
	h, err := s.holdRunning(ctx, p, turn)
	if err != nil {
		s.countForNow(ctx, p, turn)
	}
	s.watchHold(h)
	return err
}

func (s *Service) countsTurn(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countsLocked(turn)
}

func (s *Service) countsLocked(turn string) bool {
	_, provisional := s.provisional[turn]
	return provisional || s.holds[turn] != nil
}

func (s *Service) countForNow(ctx context.Context, p conversations.Principal, turn string) {
	if s.countsTurn(turn) {
		return
	}
	slot, err := s.reserveSlot(ctx, p)
	if err != nil {
		slog.WarnContext(ctx, "cli turn: counting a turn that may run; trying again", "turn", turn, "err", err)
		return
	}
	s.mu.Lock()
	counted := s.countsLocked(turn)
	if !counted {
		s.provisional[turn] = slot
	}
	s.mu.Unlock()
	if counted {
		slot.Release(ctx)
	}
}

func (s *Service) dropProvisional(ctx context.Context, running ...countedTurns) {
	var over []*budgets.Reservation
	s.mu.Lock()
	for turn, slot := range s.provisional {
		if !slices.ContainsFunc(running, func(r countedTurns) bool { _, runs := r[turn]; return runs }) {
			delete(s.provisional, turn)
			over = append(over, slot)
		}
	}
	s.mu.Unlock()
	for _, slot := range over {
		slot.Release(ctx)
	}
}

func (s *Service) recordedTurns(ctx context.Context) (countedTurns, error) {
	held, err := budgets.HeldTurns(ctx, s.db)
	if err != nil {
		return nil, err
	}
	running := countedTurns{}
	for _, t := range held {
		running[t.ID] = conversations.Principal{User: t.User, Workspace: t.Workspace}
	}
	started, err := unattended.MayRun(ctx, s.db)
	if err != nil {
		return nil, err
	}
	for _, r := range started {
		running[r.Turn] = conversations.Principal{User: r.User, Workspace: r.Workspace, Conversation: r.Conversation}
	}
	return running, s.openTurns(ctx, running)
}

func (s *Service) workersTurns(ctx context.Context) ([]cliworker.KnownTurn, error) {
	if s.worker == nil || s.mode == Off {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.inventoryWait)
	defer cancel()
	return s.worker.knownTurns(ctx)
}

func (s *Service) unrecordedTurns(ctx context.Context, recorded countedTurns, known []cliworker.KnownTurn) (countedTurns, error) {
	running := countedTurns{}
	for _, t := range known {
		if _, counted := recorded[t.ID]; counted || t.Over {
			continue
		}
		p := conversations.Principal{User: t.User, Conversation: t.Conversation}
		if err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT workspace_id FROM conversations WHERE id = ?), 0)`, t.Conversation).Scan(&p.Workspace); err != nil {
			return nil, err
		}
		running[t.ID] = p
	}
	return running, nil
}

func (s *Service) openTurns(ctx context.Context, into countedTurns) error {
	rows, err := s.db.QueryContext(ctx, `SELECT turn_id, user_id, workspace_id, conversation_id FROM node_turns t WHERE t.ended_at IS NULL OR `+owedStop)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var turn string
		var p conversations.Principal
		if err := rows.Scan(&turn, &p.User, &p.Workspace, &p.Conversation); err != nil {
			return err
		}
		into[turn] = p
	}
	return rows.Err()
}
