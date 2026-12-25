package integrations

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var errCursorStale = errors.New("mailbox cursor or integration changed")
var errCursorInvalid = errors.New("invalid mailbox cursor")

type imapCursor struct {
	UIDValidity  uint32
	NextUID      uint32
	RescanSince  string
	LastFullPoll time.Time
	CaughtUp     int64
	Version      int64
}

type imapSnapshot struct {
	Credentials Credentials
	Revision    int64
	Since       time.Time
	Approvals   int64
	Cursor      *imapCursor
}

func (s *Store) imapSnapshot(ctx context.Context, workspace, integration int64) (snapshot imapSnapshot, err error) {
	err = s.read(ctx, func(tx *sql.Tx) error {
		if snapshot.Credentials, err = s.openCredentials(ctx, tx, workspace, integration); err != nil {
			return err
		}
		var since string
		err = tx.QueryRowContext(ctx, `SELECT mailbox_revision, coalesce(mailbox_since, ''), mail_approvals FROM integrations WHERE id = ? AND workspace_id = ? AND provider = 'email_imap' AND disabled_at IS NULL`, integration, workspace).Scan(&snapshot.Revision, &since, &snapshot.Approvals)
		if errors.Is(err, sql.ErrNoRows) {
			return errCursorStale
		}
		if err != nil {
			return err
		}
		if snapshot.Since, err = optionalTime(since); err != nil {
			return err
		}
		var c imapCursor
		var lastFullPoll string
		err = tx.QueryRowContext(ctx, `SELECT uidvalidity, next_uid, coalesce(rescan_since, ''), coalesce(last_full_poll_at, ''),
			coalesce(caught_up_approval, 0), version FROM integration_cursors WHERE integration_id = ?`, integration).
			Scan(&c.UIDValidity, &c.NextUID, &c.RescanSince, &lastFullPoll, &c.CaughtUp, &c.Version)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if c.LastFullPoll, err = optionalTime(lastFullPoll); err != nil {
			return err
		}
		snapshot.Cursor = &c
		return nil
	})
	return snapshot, err
}

func optionalTime(stamp string) (time.Time, error) {
	if stamp == "" {
		return time.Time{}, nil
	}
	return time.Parse(timeFormat, stamp)
}

func (s *Store) optionalStamp(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: s.stamp(t), Valid: true}
}

func (s *Store) correctMailboxSince(ctx context.Context, integration int64, recorded, corrected time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE integrations SET mailbox_since = ? WHERE id = ? AND mailbox_since = ?`, s.stamp(corrected), integration, s.stamp(recorded))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errCursorStale
	}
	return nil
}

func (s *Store) saveIMAPCursor(ctx context.Context, workspace, integration, revision int64, expected *imapCursor, next imapCursor) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		return s.saveIMAPCursorTx(ctx, tx, workspace, integration, revision, expected, next)
	})
}

func (s *Store) saveIMAPCursorTx(ctx context.Context, tx *sql.Tx, workspace, integration, revision int64, expected *imapCursor, next imapCursor) error {
	if revision < 1 || next.UIDValidity == 0 || next.NextUID == 0 {
		return errCursorInvalid
	}
	if next.RescanSince != "" {
		if _, err := time.Parse(time.DateOnly, next.RescanSince); err != nil {
			return errCursorInvalid
		}
	}
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT mailbox_revision FROM integrations WHERE id = ? AND workspace_id = ? AND provider = 'email_imap' AND disabled_at IS NULL`, integration, workspace).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return errCursorStale
	}
	if err != nil {
		return err
	}
	if current != revision {
		return errCursorStale
	}
	var result sql.Result
	if expected == nil {
		result, err = tx.ExecContext(ctx, `INSERT INTO integration_cursors (integration_id, uidvalidity, next_uid, rescan_since, last_full_poll_at, caught_up_approval, version, updated_at)
			VALUES (?, ?, ?, ?, ?, nullif(?, 0), 1, ?) ON CONFLICT DO NOTHING`,
			integration, next.UIDValidity, next.NextUID, nullString(next.RescanSince), s.optionalStamp(next.LastFullPoll), next.CaughtUp, s.stamp(s.now()))
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE integration_cursors SET uidvalidity = ?, next_uid = ?, rescan_since = ?, last_full_poll_at = ?,
			caught_up_approval = nullif(?, 0), version = version + 1, updated_at = ? WHERE integration_id = ? AND version = ?`,
			next.UIDValidity, next.NextUID, nullString(next.RescanSince), s.optionalStamp(next.LastFullPoll), next.CaughtUp, s.stamp(s.now()), integration, expected.Version)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errCursorStale
	}
	return nil
}
