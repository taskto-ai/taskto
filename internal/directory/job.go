package directory

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/suspension"
)

var errTimedOut = errors.New("directory: the pull ran past the scheduler's time limit")

type connection struct {
	id             string
	clientID       string
	secret         Secret
	refresh        Secret
	lastOccurrence string
	lastOutcome    string
}

func (s *Service) load(ctx context.Context, workspace int64) (connection, error) {
	var c connection
	var secret, refresh []byte
	var outcome sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT connection_id, client_id, sealed_client_secret, sealed_refresh_token, last_occurrence, last_outcome
		FROM directory_connections WHERE workspace_id = ?`, workspace).Scan(&c.id, &c.clientID, &secret, &refresh, &c.lastOccurrence, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return connection{}, ErrNotConnected
	}
	if err != nil {
		return connection{}, err
	}
	c.lastOutcome = outcome.String
	plainSecret, err := s.key.Open(secret, sealAD(workspace, c.id, "client_secret"))
	if err != nil {
		return c, errUnexpected
	}
	plainRefresh, err := s.key.Open(refresh, sealAD(workspace, c.id, "refresh_token"))
	if err != nil {
		return c, errUnexpected
	}
	c.secret, c.refresh = Secret(plainSecret), Secret(plainRefresh)
	return c, nil
}

func (s *Service) live(j schedule.Job, connectionID string) func(context.Context) error {
	return func(ctx context.Context) error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		holds, err := s.sched.Holds(ctx, tx, j)
		if err != nil {
			return err
		}
		var same bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM directory_connections WHERE workspace_id = ? AND connection_id = ?)`,
			j.WorkspaceID, connectionID).Scan(&same); err != nil {
			return err
		}
		suspended, err := suspension.Is(ctx, tx, j.WorkspaceID)
		if err != nil {
			return err
		}
		if !holds || !same || suspended {
			return errNotLive
		}
		return nil
	}
}

func (s *Service) run(ctx context.Context, j schedule.Job) error {
	c, err := s.load(ctx, j.WorkspaceID)
	switch {
	case errors.Is(err, ErrNotConnected):
		return schedule.Permanent(err)
	case errors.Is(err, errUnexpected):
		return s.record(ctx, j, c.id, Result{}, codeUnexpected)
	case err != nil:
		return err
	}
	if c.lastOccurrence == j.Occurrence() && c.lastOutcome == outcomeOK {
		return nil
	}
	select {
	case <-s.wait:
	case <-ctx.Done():
		return ctx.Err()
	}
	res, pullErr := s.pull(ctx, c, j)
	if ctx.Err() != nil {
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ctx.Err()
		}
		pullErr = errTimedOut
	}
	if errors.Is(pullErr, errNotLive) {
		return nil
	}
	code := failureCode(pullErr)
	if err := s.record(ctx, j, c.id, res, code); err != nil {
		return err
	}
	switch {
	case pullErr == nil:
		return nil
	case errors.Is(pullErr, errConsentRevoked):
		return schedule.Permanent(pullErr)
	case errors.Is(pullErr, errUnavailable), errors.Is(pullErr, errIncomplete), errors.Is(pullErr, errTimedOut):
		return pullErr
	}
	slog.Warn("directory: a pull failed", "workspace", j.WorkspaceID, "code", code)
	return nil
}

func (s *Service) pull(ctx context.Context, c connection, j schedule.Job) (Result, error) {
	token, err := s.google.Access(ctx, c.clientID, c.secret, c.refresh)
	if err != nil {
		return Result{}, err
	}
	people, err := s.google.Users(ctx, token)
	if err != nil {
		return Result{}, err
	}
	listed := listing{listed: people, confirmedGone: func(ctx context.Context) (map[string]bool, error) {
		return s.google.DeletedIDs(ctx, token)
	}}
	g := &gate{live: s.live(j, c.id), limits: s.limits}
	return s.apply(ctx, s.prov, j.WorkspaceID, listed, g)
}

func failureCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errConsentRevoked):
		return codeConsentRevoked
	case errors.Is(err, errRefused):
		return codeRefused
	case errors.Is(err, errUnavailable):
		return codeUnreachable
	case errors.Is(err, errEmptyDirectory):
		return codeEmptyDirectory
	case errors.Is(err, errRemovalsHeld):
		return codeRemovalsHeld
	case errors.Is(err, errIncomplete):
		return codeIncomplete
	case errors.Is(err, errTimedOut):
		return codeTimedOut
	}
	return codeUnexpected
}

func (s *Service) record(ctx context.Context, j schedule.Job, connectionID string, res Result, code string) error {
	ctx = context.WithoutCancel(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	holds, err := s.sched.Holds(ctx, tx, j)
	if err != nil || !holds {
		return err
	}
	outcome, failure := outcomeOK, any(nil)
	if code != "" {
		outcome, failure = outcomeFailed, code
	}
	stamp := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE directory_connections SET last_occurrence = ?, last_run_at = ?, last_outcome = ?, last_error = ?,
			users_created = ?, users_updated = ?, users_deactivated = ?, users_removed = ?, users_skipped = ?
		WHERE workspace_id = ? AND connection_id = ?`,
		j.Occurrence(), stamp, outcome, failure, res.Created, res.Updated, res.Deactivated, res.Removed, res.Skipped,
		j.WorkspaceID, connectionID); err != nil {
		return err
	}
	return tx.Commit()
}
