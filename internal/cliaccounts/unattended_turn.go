package cliaccounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/unattended"
)

const (
	unattendedLostText = "this turn was interrupted, and what it had already done is not known: it is never run a second time on its own, so check what it did"
	unattendedNotRun   = "this turn did not start, so the coding agent did nothing"
	unattendedNoWork   = "the server can't tell which work this turn was for, so it did not start it"
	unattendedChanged  = "this turn was sent again with other work, so the server did not start it"
	unattendedOther    = "this work was allowed on another coding agent account"
	unattendedPlace    = "a coding agent that starts on its own runs only on this server's CLI worker container"
)

var (
	findSentFor   = 30 * time.Second
	findSentEvery = time.Second
	slotEvery     = 2 * time.Second
)

func (s *Service) unattendedWork(ctx context.Context, conversation int64, inputs []int64) (*unattended.Work, error) {
	if len(s.unattended) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, kind := range s.unattended {
		w, found, err := kind.Find(ctx, tx, conversation, inputs)
		if err != nil {
			return nil, err
		}
		if found {
			w.Kind, w.Conversation = kind.Name(), conversation
			return &w, nil
		}
	}
	return nil, nil
}

func (s *Service) workOf(ctx context.Context, conversation int64, turn string, inputs []int64) (*unattended.Work, error) {
	r, found, err := unattended.ByTurn(ctx, s.db, turn)
	if err != nil {
		return nil, err
	}
	if found {
		return &r.Work, nil
	}
	return s.unattendedWork(ctx, conversation, inputs)
}

func submissionOf(req turnRequest) string {
	b, _ := json.Marshal(struct {
		Inputs  []int64
		Prompt  string
		History []historyEntry `json:",omitempty"`
	}{req.Inputs, req.Prompt, req.History})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Service) sameSubmission(ctx context.Context, row unattended.Row, req turnRequest) (bool, error) {
	if row.Submission != submissionOf(req) {
		return false, nil
	}
	w, err := s.unattendedWork(ctx, row.Conversation, req.Inputs)
	return err == nil && w != nil && w.Kind == row.Kind && w.Item == row.Item, err
}

type unattendedTurn struct {
	s    *Service
	out  *eventWriter
	p    conversations.Principal
	req  turnRequest
	work unattended.Work
	id   string
	sent bool
}

func (u *unattendedTurn) done(status cliworker.Status, text string) {
	u.out.write(cliworker.Event{Type: cliworker.EventDone, Status: status, Text: text})
}

func (u *unattendedTurn) lost(ctx context.Context, why string, err error) {
	writeLost(ctx, u.out, u.p, u.id, why, err)
}

func writeLost(ctx context.Context, out *eventWriter, p conversations.Principal, turn, why string, err error) {
	slog.WarnContext(ctx, "cli turn: an unattended turn has unknown effects", "conversation", p.Conversation, "turn", turn, "why", why, "err", err)
	out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, EffectsUnknown: true, Text: unattendedLostText})
}

func (u *unattendedTurn) refuse(ctx context.Context, reason string, status cliworker.Status, text string) {
	if err := u.end(ctx, reason, status); err != nil {
		slog.ErrorContext(ctx, "cli turn: recording why an unattended turn did not start", "conversation", u.p.Conversation, "turn", u.id, "err", err)
	}
	u.done(status, text)
}

func (u *unattendedTurn) end(ctx context.Context, reason string, status cliworker.Status) error {
	ctx = context.WithoutCancel(ctx)
	tx, err := u.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := unattended.StopTurn(ctx, tx, u.id, reason); err != nil {
		return err
	}
	if !u.sent {
		if _, err := unattended.Finish(ctx, tx, u.s.kindOf(u.work.Kind), u.id, unattended.Outcome{Known: true, Status: string(status)}, u.s.clock()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if u.sent {
		u.s.stopNow(u.id)
	}
	return nil
}

func (s *Service) handleUnattended(ctx context.Context, out *eventWriter, p conversations.Principal, req turnRequest, id string) {
	u := &unattendedTurn{s: s, out: out, p: p, req: req, work: *req.work, id: id, sent: true}
	if s.shownAsLost(ctx, out, p, id) {
		return
	}
	if s.mode != Container || s.worker == nil {
		u.done(cliworker.StatusFailed, unattendedPlace)
		return
	}
	unlock, err := s.lockTurn(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	row, found, err := unattended.ByWork(ctx, s.db, u.work)
	switch {
	case err != nil:
		u.lost(ctx, "its record could not be read", err)
	case found && row.Turn != id:
		u.lost(ctx, "the work already had a turn", nil)
	case found && (row.State == unattended.Ended || row.MayHaveRun() || row.StopReason != ""):
		unlock()
		s.followUnattended(ctx, u, row)
	default:
		if found {
			if same, err := s.sameSubmission(ctx, row, req); err != nil {
				u.lost(ctx, "what was sent again could not be read", err)
				return
			} else if !same {
				u.done(cliworker.StatusFailed, unattendedChanged)
				return
			}
		}
		if t, ok := s.startUnattended(ctx, u); ok {
			unlock()
			s.chain(ctx, out, p, req, id, t, *req.ModelRevision, false, true)
		}
	}
}

func (s *Service) followUnattended(ctx context.Context, u *unattendedTurn, row unattended.Row) {
	t, found, err := s.findSentTurn(ctx, u.p.User, u.id)
	if s.shownAsLost(ctx, u.out, u.p, u.id) {
		return
	}
	switch {
	case err == nil && found:
		s.showUnattended(ctx, u, t)
	case row.MayHaveRun():
		u.lost(ctx, "the worker doesn't have it", err)
	default:
		u.done(cliworker.StatusStopped, unattendedNotRun)
	}
}

func (s *Service) showUnattended(ctx context.Context, u *unattendedTurn, t Turn) {
	if sp := t.Spec(); sp.User != u.p.User || sp.Conversation != u.p.Conversation || sp.CLI != u.req.CLI || sp.Permissions != cliworker.Ask {
		u.lost(ctx, "the worker runs it another way", nil)
		return
	}
	rev, owned := s.revisionAfter(ctx, u.p, u.id, *u.req.ModelRevision)
	s.chain(ctx, u.out, u.p, u.req, u.id, t, rev, true, owned)
}

func (s *Service) findSentTurn(ctx context.Context, user int64, id string) (Turn, bool, error) {
	deadline := time.Now().Add(findSentFor)
	for {
		t, found, err := s.worker.FindTurn(user, id)
		if err == nil || !outage(err) || time.Now().After(deadline) {
			return t, found, err
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(findSentEvery):
		}
	}
}

func (s *Service) startUnattended(ctx context.Context, u *unattendedTurn) (Turn, bool) {
	goesOn := u.work.AfterWait != "" && u.req.Pinned && u.req.ResumeAttempt != ""
	if goesOn {
		u.req.Pinned, u.req.ResumeAttempt = false, ""
	}
	req, w := u.req, u.work
	if err := u.claim(ctx); err != nil {
		u.stoppedBy(ctx, err)
		return nil, false
	}
	if string(req.CLI) != w.CLI || req.Model != w.Model || w.Account == "" || req.Account != w.Account || req.Pinned || req.ResumeAttempt != "" || goesOn != (w.AfterWait != "") {
		u.refuse(ctx, unattended.ReasonNotAllowed, cliworker.StatusFailed, unattendedOther)
		return nil, false
	}
	ok, err := s.cliAvailable(ctx, req.CLI)
	if ctx.Err() != nil {
		return nil, false
	}
	if err != nil || !ok {
		u.refuse(ctx, unattended.ReasonUnavailable, cliworker.StatusFailed, req.CLI.Name()+" isn't available on this server's CLI worker")
		return nil, false
	}
	d, err := s.turnDecision(ctx, u.p, req)
	if ctx.Err() != nil {
		return nil, false
	}
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "cli turn: choosing the account of an unattended turn", "conversation", u.p.Conversation, "err", err)
		u.refuse(ctx, unattended.ReasonUnavailable, cliworker.StatusFailed, "the coding agent account could not be checked")
		return nil, false
	case d.login || d.refusal != "":
		u.refuse(ctx, unattended.ReasonLoginRequired, cliworker.StatusLoginRequired, req.CLI.Name()+" needs you to sign in again")
		return nil, false
	case d.c.shared != nil || d.c.free || d.c.row.node != 0 || d.c.cli() != req.CLI:
		u.refuse(ctx, unattended.ReasonNotAllowed, cliworker.StatusFailed, unattendedOther)
		return nil, false
	}
	if limited, _ := d.c.waitReset(req.CLI, req.Model, time.Now()); limited {
		if err := u.end(ctx, unattended.ReasonLimited, cliworker.StatusFailed); err != nil {
			slog.ErrorContext(ctx, "cli turn: recording a usage limit", "turn", u.id, "err", err)
		}
		u.out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Limited: true, Text: "the account has reached its usage limit"})
		return nil, false
	}
	if err := s.workerOutdated(ctx, u.p.User); err != nil {
		u.stoppedBy(ctx, err)
		return nil, false
	}
	reserved, err := u.reserve(ctx, d.c)
	if err != nil {
		u.stoppedBy(ctx, err)
		return nil, false
	}
	hold := s.holdTurn(ctx, u.id, u.p, reserved)
	u.sent = true
	t, err := s.start(ctx, u.p, req, u.id, d.c, "")
	if err != nil {
		u.stoppedBy(ctx, err)
		s.settleHold(ctx, hold, err)
		return nil, false
	}
	return t, true
}

func (u *unattendedTurn) claim(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	s := u.s
	acct, err := s.Account(ctx, u.p.User)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	early, err := unattended.TakeEarlyStop(ctx, tx, u.id)
	if err != nil {
		return err
	}
	refusal := s.stillAllowed(ctx, tx, u.work)
	if refusal == nil && (early || s.isStopped(u.id)) {
		refusal = errTurnStopped
	}
	if refusal != nil {
		return errors.Join(refusal, u.recordRefusal(ctx, tx, acct.Identity, refusal))
	}
	_, fresh, err := unattended.Claim(ctx, tx, u.work, acct.Identity, u.id, submissionOf(u.req), s.clock())
	if _, refused := unattended.AsRefusal(err); refused {
		return errors.Join(err, u.recordRefusal(ctx, tx, acct.Identity, err))
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	u.sent = !fresh
	return nil
}

func (u *unattendedTurn) recordRefusal(ctx context.Context, tx *sql.Tx, identity string, refusal error) error {
	status := cliworker.StatusFailed
	if errors.Is(refusal, errTurnStopped) {
		status = cliworker.StatusStopped
	} else if _, ok := unattended.AsRefusal(refusal); !ok {
		return nil
	}
	reason := whyStopped(refusal)
	if err := unattended.StopTurn(ctx, tx, u.id, reason); err != nil {
		return err
	}
	if err := unattended.Refused(ctx, tx, u.s.kindOf(u.work.Kind), u.work, identity, u.id, reason, string(status), u.s.clock()); err != nil {
		return err
	}
	return tx.Commit()
}

func (u *unattendedTurn) stoppedBy(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	if exceeded, ok := budgets.AsExceeded(err); ok {
		u.refuse(ctx, unattended.ReasonBudget, cliworker.StatusFailed, exceeded.API().Error())
		return
	}
	if refused, ok := unattended.AsRefusal(err); ok {
		u.refuse(ctx, refused.Reason, cliworker.StatusFailed, refused.Text)
		return
	}
	switch {
	case errors.Is(err, errTurnStopped):
		u.refuse(ctx, unattended.ReasonStopped, cliworker.StatusStopped, "")
	case errors.Is(err, unattended.ErrUsed):
		u.lost(ctx, "the work already had a turn", err)
	default:
		slog.ErrorContext(ctx, "cli turn: an unattended turn did not start", "conversation", u.p.Conversation, "turn", u.id, "err", err)
		u.refuse(ctx, unattended.ReasonUnavailable, cliworker.StatusFailed, "the turn could not start on the CLI worker")
	}
}

func (u *unattendedTurn) reserve(ctx context.Context, c choice) (*budgets.Reservation, error) {
	for told := false; ; told = true {
		reserved, err := u.s.reserveTurn(ctx, u.p, u.id, c, u.req.CLI, u.req.Model)
		if _, full := instancelimits.AsFull(err); !full {
			return reserved, err
		}
		if !told {
			u.out.write(cliworker.Event{Type: cliworker.EventNotice, Text: "waiting for another turn to finish"})
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(slotEvery):
		}
		if err := u.s.mayGoOn(ctx, u.id); err != nil {
			return nil, err
		}
	}
}

func (s *Service) sendUnattended(spec cliworker.TurnSpec) (Turn, bool, error) {
	spec.AwaitsStart = true
	t, attached, err := s.worker.StartTurn(spec)
	if err != nil {
		return nil, false, err
	}
	s.beginWhenReady(spec.User, t)
	return t, attached, nil
}

func (s *Service) beginWhenReady(user int64, t Turn) {
	id := t.Spec().ID
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.closing:
		return
	default:
	}
	if s.beginning[id] {
		return
	}
	s.beginning[id] = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.beginning, id)
		}()
		ctx, cancel := s.untilClosed()
		defer cancel()
		for seen := 0; ; {
			launch, last, ok := s.awaitReady(ctx, t, seen)
			if !ok {
				return
			}
			seen = last
			if err := s.letGo(ctx, user, id, launch); err != nil {
				slog.Info("cli turn: an unattended turn was not let go", "turn", id, "launch", launch, "err", err)
				s.stopFor(ctx, id, err)
				return
			}
		}
	}()
}

func (s *Service) awaitReady(ctx context.Context, t Turn, seen int) (launch, last int, ok bool) {
	for {
		events, done, err := t.Wait(ctx, seen)
		for _, e := range events {
			seen = e.Seq
			if e.Type == cliworker.EventReady {
				return e.Launch, seen, true
			}
		}
		if done || ctx.Err() != nil || err != nil && !outage(err) {
			return 0, seen, false
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return 0, seen, false
			case <-time.After(beginRetry):
			}
		}
	}
}
