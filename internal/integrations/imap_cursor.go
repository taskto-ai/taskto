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
	UIDValidity uint32
	NextUID     uint32
	RescanSince string
	StartAt     time.Time
	Version     int64
	SavedAt     time.Time
}

type imapSnapshot struct {
	Credentials Credentials
	Revision    int64
	Since       time.Time
	Cursor      *imapCursor
}

func (s *Store) imapSnapshot(ctx context.Context, workspace, integration int64) (snapshot imapSnapshot, err error) {
	err = s.read(ctx, func(tx *sql.Tx) error {
		if snapshot.Credentials, err = s.openCredentials(ctx, tx, workspace, integration); err != nil {
			return err
		}
		var since, startAt, savedAt string
		err = tx.QueryRowContext(ctx, `SELECT mailbox_revision, coalesce(mailbox_since, '') FROM integrations WHERE id = ? AND workspace_id = ? AND provider = 'email_imap' AND disabled_at IS NULL`, integration, workspace).Scan(&snapshot.Revision, &since)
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
		err = tx.QueryRowContext(ctx, `SELECT uidvalidity, next_uid, coalesce(rescan_since, ''), coalesce(start_at, ''), version, updated_at FROM integration_cursors WHERE integration_id = ?`, integration).Scan(&c.UIDValidity, &c.NextUID, &c.RescanSince, &startAt, &c.Version, &savedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if c.StartAt, err = optionalTime(startAt); err != nil {
			return err
		}
		if c.SavedAt, err = time.Parse(timeFormat, savedAt); err != nil {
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
		if _, err := time.Parse("2006-01-02", next.RescanSince); err != nil {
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
		result, err = tx.ExecContext(ctx, `INSERT INTO integration_cursors (integration_id, uidvalidity, next_uid, rescan_since, start_at, version, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?) ON CONFLICT DO NOTHING`, integration, next.UIDValidity, next.NextUID, nullString(next.RescanSince), s.optionalStamp(next.StartAt), s.stamp(s.now()))
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE integration_cursors SET uidvalidity = ?, next_uid = ?, rescan_since = ?, start_at = ?, version = version + 1, updated_at = ? WHERE integration_id = ? AND version = ?`, next.UIDValidity, next.NextUID, nullString(next.RescanSince), s.optionalStamp(next.StartAt), s.stamp(s.now()), integration, expected.Version)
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
