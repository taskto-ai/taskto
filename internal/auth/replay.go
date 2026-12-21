package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Service) ReplayMemberRemovalTx(ctx context.Context, tx *sql.Tx, workspaceID, userID, generation int64) (bool, bool, error) {
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT generation FROM memberships WHERE workspace_id = ? AND user_id = ?`,
		workspaceID, userID).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, nil
	case err != nil:
		return false, false, err
	case current != generation:
		return false, false, nil
	}
	if _, err := leave(ctx, tx, workspaceID, userID, false); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func (s *Service) ReplayDisableTx(ctx context.Context, tx *sql.Tx, userID int64) (bool, bool, error) {
	disabled, err := s.isDisabled(ctx, tx, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, nil
	case err != nil:
		return false, false, err
	case disabled:
		return true, false, nil
	}
	if _, _, err := s.endAccount(ctx, tx, userID, nil, nil); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func (s *Service) ReplayDeletionTx(ctx context.Context, tx *sql.Tx, userID int64, requested time.Time, purged bool) (bool, bool, error) {
	var disabled, pending bool
	err := tx.QueryRowContext(ctx, `
		SELECT u.disabled_at IS NOT NULL, EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = u.id)
		FROM users u WHERE u.id = ?`, userID).Scan(&disabled, &pending)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, nil
	case err != nil:
		return false, false, err
	case pending:
		return true, false, nil
	}
	purgeAt := requested
	if !purged {
		grace, err := s.graceIn(ctx, tx)
		if err != nil {
			return false, false, err
		}
		purgeAt = requested.Add(grace)
	}
	if _, _, err := s.markDeletion(ctx, tx, userID, disabled, requested, purgeAt); err != nil {
		return false, false, err
	}
	return true, true, nil
}
