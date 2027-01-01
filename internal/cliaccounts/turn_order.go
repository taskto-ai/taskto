package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

var errUnrecorded = errors.New("the turn started, but its record could not be saved")

var errSessionLost = unattended.Refuse(unattended.ReasonSessionLost, "the coding agent's session can't be continued, so the work it had begun is not sent again")

const (
	authorizeFor = 2 * time.Second
	deliverRetry = 100 * time.Millisecond
)

func (s *Service) SetUnattended(kinds ...unattended.Kind) { s.unattended = kinds }

func (s *Service) kindOf(name string) unattended.Kind {
	for _, k := range s.unattended {
		if k.Name() == name {
			return k
		}
	}
	return nil
}

func (s *Service) stillAllowed(ctx context.Context, tx *sql.Tx, w unattended.Work) error {
	kind := s.kindOf(w.Kind)
	if kind == nil {
		return unattended.Refuse(unattended.ReasonNotAllowed, "nothing on this server starts this kind of work")
	}
	p, err := conversations.PrincipalOf(ctx, tx, w.Conversation)
	if errors.Is(err, conversations.ErrInactive) || errors.Is(err, conversations.ErrShared) || err == nil && (p.User != w.User || p.Workspace != w.Workspace) {
		return unattended.Refuse(unattended.ReasonNotAllowed, "this conversation can't run an agent for its owner now")
	}
	if err != nil {
		return err
	}
	if s.policy == nil {
		return agentpolicy.ErrNoPolicy
	}
	policy := agentpolicy.On(s.policy, tx)
	external, err := policy.Admit(ctx, agentpolicy.Request{Workspace: w.Workspace, Kind: agentpolicy.KindToolCall, Class: string(agenttools.ClassExternal)})
	if err != nil {
		return err
	}
	if !external.Allowed {
		return unattended.Refuse(string(external.Reason), errToolDenied.Error())
	}
	provider := cliProviderPrefix + w.CLI
	if err := agentpolicy.CheckModel(ctx, policy, w.User, w.Workspace, choice{}.source(), provider, w.Model); err != nil {
		if denied, ok := agentpolicy.AsDenied(err); ok {
			return unattended.Refuse(string(denied.Reason), "this workspace's agent policy doesn't allow this coding agent")
		}
		return err
	}
	login, ok, err := RoutineLogin(ctx, tx, w.Workspace, w.User, provider, w.Model, w.Account)
	if err != nil {
		return err
	}
	if !ok || login != w.Login {
		return unattended.Refuse(unattended.ReasonLoginRequired, "the coding agent account its owner chose was changed or signed out")
	}
	return kind.Allowed(ctx, tx, w)
}

func (s *Service) mayGoOn(ctx context.Context, turn string) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	r, found, err := unattended.ByTurn(ctx, tx, turn)
	switch {
	case err != nil:
		return err
	case !found || r.State == unattended.Ended || r.StopReason != "" || s.isStopped(turn):
		return errTurnStopped
	}
	return s.rowAllowed(ctx, tx, r)
}

func (s *Service) rowAllowed(ctx context.Context, tx *sql.Tx, r unattended.Row) error {
	if err := s.stillAllowed(ctx, tx, r.Work); err != nil || !r.Files || !r.MayHaveRun() {
		return err
	}
	return s.copiesAllowed(ctx, tx, r)
}

func (s *Service) authorize(ctx context.Context, turn string, w reached, deliver func(ctx context.Context, m cliworker.Mark) error) error {
	unlock, err := s.authorizing.lock(ctx, turn)
	if err != nil {
		return err
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authorizeFor)
	defer cancel()
	var mark cliworker.Mark
	if err := deliverAgain(ctx, func(ctx context.Context) (err error) {
		mark, err = markOf(ctx, w)
		return err
	}); err != nil {
		return err
	}
	if err := s.mayGoOn(ctx, turn); err != nil {
		return err
	}
	if err = deliver(ctx, mark); startUnknown(err) {
		s.markStopped(turn)
	}
	return err
}

func markOf(ctx context.Context, w reached) (cliworker.Mark, error) {
	m, err := w.mark(ctx)
	if errors.Is(err, cliworker.ErrNotFound) || err == nil && !m.WebOff {
		return m, unattended.Refuse(unattended.ReasonOutdated, "this server's CLI worker is too old to start a coding agent on its own: update it")
	}
	return m, err
}

func (s *Service) workerOutdated(ctx context.Context, user int64) error {
	reached, err := s.worker.reach(ctx, user)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, authorizeFor)
	defer cancel()
	_, err = markOf(ctx, reached)
	if _, refused := unattended.AsRefusal(err); refused {
		return err
	}
	return nil
}

func deliverAgain(ctx context.Context, deliver func(ctx context.Context) error) error {
	for {
		err := deliver(ctx)
		if err == nil || !startUnknown(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(deliverRetry):
		}
	}
}

func whyStopped(err error) string {
	refused, ok := unattended.AsRefusal(err)
	switch {
	case ok:
		return refused.Reason
	case errors.Is(err, errTurnStopped):
		return unattended.ReasonStopped
	case startUnknown(err), errors.Is(err, errUnrecorded):
		return unattended.ReasonUnknown
	}
	return unattended.ReasonUnavailable
}

func (s *Service) stopFor(ctx context.Context, turn string, err error) {
	if _, oweErr := s.oweStop(ctx, turn, whyStopped(err)); oweErr != nil {
		slog.ErrorContext(ctx, "cli turn: recording that an unattended turn is stopped; it is given no other authorization", "turn", turn, "err", oweErr)
	}
	s.stopNow(turn)
}

func (s *Service) PolicySaved(ctx context.Context, tx *sql.Tx, workspace int64, denied []agentpolicy.SpaceRef) error {
	open, err := unattended.OpenIn(ctx, tx, workspace)
	if err != nil {
		return err
	}
	for _, r := range open {
		err := s.rowAllowed(ctx, tx, r)
		refused, ok := unattended.AsRefusal(err)
		if err != nil && !ok {
			return err
		}
		if ok {
			if err := unattended.StopTurn(ctx, tx, r.Turn, refused.Reason); err != nil {
				return err
			}
		}
	}
	for _, space := range denied {
		if err := unattended.StopFilesOf(ctx, tx, workspace, space.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) answerOnServer(ctx context.Context, user, conversation int64, id string, allow bool) error {
	if !allow || len(s.unattended) == 0 {
		return s.worker.Answer(ctx, user, conversation, id, allow)
	}
	asked, err := s.worker.Permissions(ctx, user, conversation)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(asked, func(q cliworker.PermissionRequest) bool { return q.ID == id })
	if i < 0 {
		return cliworker.ErrNoPermission
	}
	turn := asked[i].Turn
	r, governed, err := unattended.ByTurn(ctx, s.db, turn)
	if err != nil {
		return err
	}
	if !governed {
		return s.worker.Answer(ctx, user, conversation, id, true)
	}
	if r.User != user || r.Conversation != conversation || r.State == unattended.Ended || !r.MayHaveRun() {
		return cliworker.ErrNoPermission
	}
	if err := s.followWait(ctx, r.Work); err != nil {
		return err
	}
	reached, err := s.worker.reach(ctx, user)
	if err != nil {
		return err
	}
	delivered := false
	err = s.authorize(ctx, turn, reached, func(ctx context.Context, m cliworker.Mark) error {
		delivered = true
		return reached.allow(ctx, turn, id, m)
	})
	_, refused := unattended.AsRefusal(err)
	switch {
	case refused || errors.Is(err, errTurnStopped):
		s.stopFor(ctx, turn, err)
		return cliworker.ErrNoPermission
	case delivered && err != nil && !errors.Is(err, cliworker.ErrNoPermission):
		slog.WarnContext(ctx, "cli turn: whether an answer arrived is unknown, so the turn is stopped", "turn", turn, "err", err)
		s.stopFor(ctx, turn, cliworker.ErrBadReply)
	}
	return err
}

func (s *Service) letGo(ctx context.Context, user int64, turn string, launch int) error {
	reached, err := s.worker.reach(ctx, user)
	if err != nil {
		return err
	}
	if err := s.mayGoOn(ctx, turn); err != nil {
		return err
	}
	if launch > 1 {
		if r, _, err := unattended.ByTurn(ctx, s.db, turn); err != nil || r.Continues {
			return errors.Join(err, errSessionLost)
		}
	}
	offered, err := unattended.Offer(ctx, s.db, turn, launch)
	if err != nil {
		return err
	}
	if !offered {
		return errTurnStopped
	}
	err = s.authorize(ctx, turn, reached, func(ctx context.Context, m cliworker.Mark) error {
		return deliverAgain(ctx, func(ctx context.Context) error { return reached.begin(ctx, turn, launch, m) })
	})
	if err != nil || launch > 1 {
		return err
	}
	if err := whileBusy(ctx, func() error { return s.markStarted(ctx, turn) }); err != nil {
		return errors.Join(errUnrecorded, err)
	}
	return nil
}

func (s *Service) markStarted(ctx context.Context, turn string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := unattended.Start(ctx, tx, turn); err != nil {
		return err
	}
	return tx.Commit()
}
