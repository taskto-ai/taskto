package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"taskto.ai/taskto/internal/unattended"
)

const (
	stopsEvery     = 5 * time.Second
	stopsBatch     = 100
	stopsAtOnce    = 8
	endedSweep     = time.Hour
	beginRetry     = time.Second
	statusReadWait = 5 * time.Second
	endWithin      = 10 * time.Second
)

func (s *Service) StartUnattended() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.closing:
		return
	default:
	}
	opens := time.AfterFunc(s.countWithin, s.openGate)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer opens.Stop()
		ctx, cancel := s.untilClosed()
		defer cancel()
		tick := time.NewTicker(stopsEvery)
		defer tick.Stop()
		var swept time.Time
		s.recount.Store(true)
		told := ""
		for {
			if s.recount.Swap(false) {
				err := s.RebuildHolds(ctx)
				if err != nil {
					s.recount.Store(true)
				}
				if err != nil && ctx.Err() == nil && err.Error() != told {
					told = err.Error()
					slog.Warn("cli turn: counting the turns that already run; trying again", "err", err)
				}
			}
			if err := s.FollowUnattended(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("cli turn: following the unattended turns; trying again", "err", err)
			}
			if err := s.StopGone(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("cli turn: stopping the turns that were declared gone; trying again", "err", err)
			}
			if time.Since(swept) > endedSweep {
				swept = time.Now()
				if err := unattended.Sweep(ctx, s.db); err != nil && ctx.Err() == nil {
					slog.Warn("cli turn: removing old unattended turns", "err", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func (s *Service) untilClosed() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (s *Service) FollowUnattended(ctx context.Context) error {
	open, err := unattended.Open(ctx, s.db, stopsBatch)
	if err != nil {
		return err
	}
	turns := make([]string, len(open))
	for i, r := range open {
		turns[i] = r.Turn
	}
	if err := unattended.Tried(ctx, s.db, turns, s.clock()); err != nil {
		return err
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures error
		slots    = make(chan struct{}, stopsAtOnce)
	)
	for _, r := range open {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := s.followTurn(ctx, r); err != nil {
				mu.Lock()
				defer mu.Unlock()
				failures = errors.Join(failures, err)
			}
		})
	}
	wg.Wait()
	return failures
}

func (s *Service) followTurn(ctx context.Context, r unattended.Row) error {
	if r.Waits {
		_, err := s.withdrawn(ctx, r.Turn)
		return err
	}
	if r.StopReason == "" && r.MayHaveRun() {
		if err := s.followWait(ctx, r.Work); err != nil && ctx.Err() == nil {
			slog.Warn("cli turn: whether a turn waits for its owner could not be read; it is read again", "turn", r.Turn, "err", err)
		}
	}
	if r.StopReason == "" {
		reason, err := s.withdrawn(ctx, r.Turn)
		if err != nil {
			return err
		}
		r.StopReason = reason
	}
	if r.StopReason == "" && s.admitting.has(r.Turn) {
		return nil
	}
	if r.Unsettled() {
		reason, err := s.settleOffer(ctx, r.Turn)
		if err != nil {
			return err
		}
		r.StopReason = reason
	}
	if s.mode != Container || s.worker == nil {
		return nil
	}
	if r.StopReason != "" {
		s.markStopped(r.Turn)
		return s.endOnWorker(ctx, r)
	}
	t, found, err := s.worker.FindTurn(r.User, r.Turn)
	switch {
	case err != nil:
		return err
	case found && t.Over():
		return s.endOnWorker(ctx, r)
	case found || !r.MayHaveRun():
		return nil
	}
	if _, err := s.oweStop(ctx, r.Turn, unattended.ReasonUnknown); err != nil {
		return err
	}
	return s.endOnWorker(ctx, r)
}

func (s *Service) endOnWorker(ctx context.Context, r unattended.Row) error {
	ctx, cancel := context.WithTimeout(ctx, endWithin)
	defer cancel()
	end, err := s.worker.endAs(ctx, r.User, r.Identity, r.Turn)
	if err != nil || !end.Over {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := unattended.Finish(ctx, tx, s.kindOf(r.Kind), r.Turn, unattended.Outcome{Known: end.Known, Launched: end.Launched, Status: string(end.Status)}, s.clock()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) settleOffer(ctx context.Context, turn string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	r, found, err := unattended.ByTurn(ctx, tx, turn)
	if err != nil || !found || !r.Unsettled() || s.isBeginning(turn) {
		return "", err
	}
	if err := unattended.StopTurn(ctx, tx, turn, unattended.ReasonUnknown); err != nil {
		return "", err
	}
	return unattended.ReasonUnknown, tx.Commit()
}

func (s *Service) isBeginning(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beginning[turn]
}

func (s *Service) withdrawn(ctx context.Context, turn string) (string, error) {
	reason, err := s.whyWithdrawn(ctx, turn)
	if err != nil || reason == "" {
		return reason, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := unattended.StopTurn(ctx, tx, turn, reason); err != nil {
		return "", err
	}
	return reason, tx.Commit()
}

func (s *Service) whyWithdrawn(ctx context.Context, turn string) (string, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	r, found, err := unattended.ByTurn(ctx, tx, turn)
	if err != nil || !found || r.State == unattended.Ended {
		return "", err
	}
	if r.StopReason != "" {
		return r.StopReason, nil
	}
	err = s.rowAllowed(ctx, tx, r)
	if refused, ok := unattended.AsRefusal(err); ok {
		if refused.Reason == "" {
			return unattended.ReasonNotAllowed, nil
		}
		return refused.Reason, nil
	}
	if err == nil && s.isStopped(turn) {
		return unattended.ReasonStopped, nil
	}
	return "", err
}

func (s *Service) settleNow(turn string) {
	ctx := context.Background()
	r, found, err := unattended.ByTurn(ctx, s.db, turn)
	if err == nil && found && r.State != unattended.Ended {
		err = s.followTurn(ctx, r)
	}
	if err != nil {
		slog.Warn("cli turn: settling an unattended turn; trying again", "turn", turn, "err", err)
	}
}

func (s *Service) oweStop(ctx context.Context, turn, reason string) (governed bool, err error) {
	ctx = context.WithoutCancel(ctx)
	if _, found, err := unattended.ByTurn(ctx, s.db, turn); err != nil || !found {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return true, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := unattended.StopTurn(ctx, tx, turn, reason); err != nil {
		return true, err
	}
	return true, tx.Commit()
}

func (s *Service) runsAsOrdinary(turn string) (over func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ordinary[turn]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ordinary[turn]--; s.ordinary[turn] == 0 {
			delete(s.ordinary, turn)
		}
	}
}

func (s *Service) knownTurn(turn string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ordinary[turn] > 0 || s.countsLocked(turn)
}

func (s *Service) stopOrRemember(ctx context.Context, conversation int64, turn string) (governed bool, err error) {
	if len(s.unattended) == 0 {
		return false, nil
	}
	ctx = context.WithoutCancel(ctx)
	known := s.knownTurn(turn)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	_, governed, err = unattended.ByTurn(ctx, tx, turn)
	if err != nil {
		return false, err
	}
	switch {
	case governed:
		err = unattended.StopTurn(ctx, tx, turn, unattended.ReasonStopped)
	case !known:
		err = unattended.StopEarly(ctx, tx, conversation, turn, s.clock())
	}
	if err != nil {
		return governed, err
	}
	return governed, tx.Commit()
}

func (s *Service) dropEarlyStop(ctx context.Context, turn string) {
	if len(s.unattended) == 0 {
		return
	}
	if _, err := unattended.TakeEarlyStop(context.WithoutCancel(ctx), s.db, turn); err != nil {
		slog.WarnContext(ctx, "cli turn: removing the early stop of an ordinary turn", "turn", turn, "err", err)
	}
}

func (s *Service) stopNow(turn string) {
	s.markStopped(turn)
	s.settleNow(turn)
}

func (s *Service) UnattendedTurnOver(ctx context.Context, w unattended.Work) (bool, error) {
	r, found, err := unattended.ByWork(ctx, s.db, w)
	return err == nil && (!found || r.State == unattended.Ended), err
}
