package clifiles

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
)

var errUnsaved = errors.New("the working folder's changes could not be saved; the folder is kept for now")

type release struct {
	force  bool
	purge  bool
	idle   bool
	within time.Duration
}

func workerAway(err error) bool {
	for _, away := range []error{ErrNodeOffline, cliworker.ErrUnreachable, cliworker.ErrBusy, cliworker.ErrRemoving, cliworker.ErrClosed, cliworker.ErrPaused} {
		if errors.Is(err, away) {
			return true
		}
	}
	return false
}

func (s *Service) saveAndReleaseConversation(ctx context.Context, conversation int64, how release) error {
	t, ok, err := s.turnOf(ctx, conversation)
	if err != nil || !ok {
		return err
	}
	t.onlyIdle = how.idle
	rows, err := s.rows(ctx, conversation)
	if err != nil {
		return err
	}
	if !how.force {
		if how.force, err = s.o.Conversations.OthersCanRead(ctx, conversation); err != nil {
			return err
		}
	}
	_, err = s.saveAndRelease(ctx, t, rows, how)
	return err
}

func (s *Service) saveAndRelease(ctx context.Context, t Turn, rows []*copyRow, how release) (cliworker.FilesSummary, error) {
	if len(rows) == 0 {
		return cliworker.FilesSummary{}, nil
	}
	if !how.force {
		ended, err := s.keptLongEnough(ctx, t.Conversation)
		if err != nil {
			return cliworker.FilesSummary{}, err
		}
		how.force = ended
	}
	saving, cancel := leavingTime(ctx, how.within)
	var done finished
	summary, err := s.finishLocked(saving, t, rows, &done)
	cancel()
	if summary.Unavailable == ReasonDisabled && !how.purge {
		return cliworker.FilesSummary{}, errOwnerDisabled
	}
	if err != nil || len(done.unsaved) > 0 || summary.Unavailable != "" {
		if workerAway(done.cause) {
			return cliworker.FilesSummary{}, done.cause
		}
		if !how.force {
			return cliworker.FilesSummary{}, errors.Join(errUnsaved, err, done.cause)
		}
		slog.WarnContext(ctx, "cli files: a working folder is removed with changes that could not be saved", "conversation", t.Conversation, "err", errors.Join(err, done.cause))
		if err != nil {
			summary.Unavailable = ReasonUnsaved
		}
		summary = givenUp(summary)
	}
	if rows, err = s.rows(ctx, t.Conversation); err != nil {
		return summary, err
	}
	err = s.releaseLocked(ctx, t, rows)
	if !errors.Is(err, cliworker.ErrBusy) {
		s.keepUntold(t.Conversation, summary)
	}
	return summary, err
}

func leavingTime(ctx context.Context, within time.Duration) (context.Context, context.CancelFunc) {
	if end, ok := ctx.Deadline(); ok {
		within = min(within, time.Until(end)*3/4)
	}
	return context.WithTimeout(ctx, within)
}

func notSaved(c cliworker.FilesChange) bool { return c.Code == CodeNotSaved }

func givenUp(summary cliworker.FilesSummary) cliworker.FilesSummary {
	if summary.Unavailable != "" {
		summary.Unavailable = ReasonUnsaved
	}
	for i := range summary.Changes {
		if summary.Changes[i].Code == CodeSaveFailed {
			summary.Changes[i].Code = CodeNotSaved
		}
	}
	return summary
}

func (s *Service) GiveBack(conversation int64, summary cliworker.FilesSummary) {
	if summary.Unavailable != ReasonUnsaved {
		summary.Unavailable = ""
	}
	summary.LeftOut = nil
	s.keepUntold(conversation, summary)
}

func (s *Service) keepUntold(conversation int64, summary cliworker.FilesSummary) {
	summary.Changes = slices.DeleteFunc(slices.Clone(summary.Changes), func(c cliworker.FilesChange) bool { return c.Outcome != string(knowledge.OutcomeRefused) })
	for i := range summary.Changes {
		summary.Changes[i].SecretFindings = nil
	}
	if summary.Empty() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.untold == nil {
		s.untold = map[int64]cliworker.FilesSummary{}
	}
	s.untold[conversation] = joined(s.untold[conversation], summary)
}

func (s *Service) tell(conversation int64) cliworker.FilesSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	summary := s.untold[conversation]
	delete(s.untold, conversation)
	return summary
}

type place struct {
	space int64
	path  string
}

func laterWins[T any](before, now []T, of func(T) place) []T {
	later := map[place]bool{}
	for _, v := range now {
		later[of(v)] = true
	}
	var out []T
	for _, v := range before {
		if !later[of(v)] {
			out = append(out, v)
		}
	}
	return append(out, now...)
}

func joined(before, now cliworker.FilesSummary) cliworker.FilesSummary {
	if now.Unavailable == "" {
		now.Unavailable = before.Unavailable
	}
	now.Changes = laterWins(before.Changes, now.Changes, func(c cliworker.FilesChange) place { return place{c.Space, c.Path} })
	now.Skipped = laterWins(before.Skipped, now.Skipped, func(c cliworker.FilesSkip) place { return place{c.Space, c.Path} })
	now.More += before.More
	capChanges(&now)
	return now
}

func (s *Service) releaseSpaceFolder(ctx context.Context, conversation, space int64, rows []*copyRow) error {
	purged := rows[slices.IndexFunc(rows, func(r *copyRow) bool { return r.space == space })]
	if purged.node == 0 && s.o.Worker == nil {
		return s.deleteCopies(ctx, purged.id)
	}
	t, ok, err := s.turnOf(ctx, conversation)
	if err != nil || !ok {
		return err
	}
	if !slices.ContainsFunc(rows, func(r *copyRow) bool { return r.space != space && r.ready }) {
		return s.releaseLocked(ctx, t, rows)
	}
	key, err := s.distrustRow(ctx, conversation, purged)
	if err != nil {
		return err
	}
	err = s.removeFolder(ctx, t, rows, purged.folder, key)
	switch {
	case err == nil:
		return s.deleteCopies(ctx, purged.id)
	case errors.Is(err, cliworker.ErrBusy):
		return errors.Join(err, s.trustAgain(ctx, []*copyRow{purged}))
	case workerAway(err), ctx.Err() != nil:
		return err
	}
	slog.WarnContext(ctx, "cli files: the folder of a purged space could not be removed alone; the whole working folder is", "conversation", conversation, "err", err)
	return s.saveAndReleaseConversation(ctx, conversation, release{force: true, purge: true, within: s.o.PurgeSave})
}

func (s *Service) distrustRow(ctx context.Context, conversation int64, r *copyRow) (copyKey string, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE cli_file_copies SET ready = 0 WHERE id = ?`, r.id); err != nil {
			return err
		}
		copyKey, err = copyKeyOf(ctx, tx, conversation)
		return err
	})
	return copyKey, err
}

func (s *Service) removeFolder(ctx context.Context, t Turn, rows []*copyRow, folder, copyKey string) error {
	worker, acct, err := s.placeOfRows(ctx, t, rows)
	if err != nil {
		return err
	}
	acct.CopyKey, acct.CopyAdopt = copyKey, true
	var nothing bytes.Buffer
	if err := tar.NewWriter(&nothing).Close(); err != nil {
		return err
	}
	_, err = worker.FilesPut(ctx, acct, t.Conversation, s.limits(), []string{folder}, &nothing)
	return err
}
