package directory

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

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
	res, pullErr := s.pull(ctx, c, j.WorkspaceID)
	if ctx.Err() != nil {
		return ctx.Err()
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
	case errors.Is(pullErr, errUnavailable):
		return pullErr
	}
	slog.Warn("directory: a pull failed", "workspace", j.WorkspaceID, "code", code)
	return nil
}

func (s *Service) pull(ctx context.Context, c connection, workspace int64) (Result, error) {
	token, err := s.google.Access(ctx, c.clientID, c.secret, c.refresh)
	if err != nil {
		return Result{}, err
	}
	people, err := s.google.Users(ctx, token)
	if err != nil {
		return Result{}, err
	}
	return s.apply(ctx, s.prov, workspace, people)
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
	}
	return codeUnexpected
}

func (s *Service) record(ctx context.Context, j schedule.Job, connectionID string, res Result, code string) error {
	tx, err := s.db.BeginTx(context.WithoutCancel(ctx), nil)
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
