package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/notifications"
)

const mailboxStallPolls = 3

func (s *Store) recordMailboxRefusal(ctx context.Context, workspace, integration, revision int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if current, err := mailboxHasRevision(ctx, tx, workspace, integration, revision); err != nil || !current {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM integration_mailbox_refusals WHERE integration_id = ? AND revision <> ?`, integration, revision)
		if err != nil {
			return err
		}
		var streak int64
		err = tx.QueryRowContext(ctx, `INSERT INTO integration_mailbox_refusals (integration_id, revision) VALUES (?, ?) ON CONFLICT(integration_id) DO NOTHING RETURNING id`, integration, revision).Scan(&streak)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return notifyMailboxAdmins(ctx, tx, workspace, integration, notifications.KindMailboxLoginRefused, fmt.Sprintf("mailbox:%d", streak))
	})
}

func (s *Store) recordMailboxStall(ctx context.Context, workspace, integration, revision int64, uidValidity, uid uint32) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if current, err := mailboxHasRevision(ctx, tx, workspace, integration, revision); err != nil || !current {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM integration_mailbox_stalls WHERE integration_id = ? AND (revision <> ? OR uidvalidity <> ? OR uid <> ?)`, integration, revision, uidValidity, uid)
		if err != nil {
			return err
		}
		var stall, polls int64
		err = tx.QueryRowContext(ctx, `INSERT INTO integration_mailbox_stalls (integration_id, revision, uidvalidity, uid, polls) VALUES (?, ?, ?, ?, 1) ON CONFLICT(integration_id) DO UPDATE SET polls = polls + 1 RETURNING id, polls`, integration, revision, uidValidity, uid).Scan(&stall, &polls)
		if err != nil || polls != mailboxStallPolls {
			return err
		}
		return notifyMailboxAdmins(ctx, tx, workspace, integration, notifications.KindMailboxStalled, fmt.Sprintf("mailbox-stall:%d", stall))
	})
}

func mailboxHasRevision(ctx context.Context, tx *sql.Tx, workspace, integration, revision int64) (bool, error) {
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT mailbox_revision FROM integrations WHERE id = ? AND workspace_id = ? AND provider = 'email_imap' AND disabled_at IS NULL`, integration, workspace).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && current == revision, err
}

func notifyMailboxAdmins(ctx context.Context, tx *sql.Tx, workspace, integration int64, kind, dedupeKey string) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.user_id FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND m.role = 'admin' AND u.disabled_at IS NULL`, workspace)
	if err != nil {
		return err
	}
	var admins []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		admins = append(admins, id)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range admins {
		if err = notifications.Add(ctx, tx, notifications.Notice{UserID: id, WorkspaceID: workspace, Kind: kind, Ref: notifications.Ref{Integration: integration}, DedupeKey: dedupeKey}); err != nil {
			return err
		}
	}
	return nil
}
