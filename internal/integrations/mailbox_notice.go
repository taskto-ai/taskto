package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/notifications"
)

func (s *Store) mailboxNotice(ctx context.Context, workspace, integration, revision int64, refused bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var current int64
		err := tx.QueryRowContext(ctx, `SELECT mailbox_revision FROM integrations WHERE id = ? AND workspace_id = ? AND provider = 'email_imap' AND disabled_at IS NULL`, integration, workspace).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if current != revision {
			return nil
		}
		if !refused {
			_, err = tx.ExecContext(ctx, `DELETE FROM integration_mailbox_refusals WHERE integration_id = ?`, integration)
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM integration_mailbox_refusals WHERE integration_id = ? AND revision <> ?`, integration, revision)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO integration_mailbox_refusals (integration_id, revision) VALUES (?, ?) ON CONFLICT(integration_id) DO NOTHING`, integration, revision)
		if err != nil {
			return err
		}
		var streak int64
		if err = tx.QueryRowContext(ctx, `SELECT id FROM integration_mailbox_refusals WHERE integration_id = ?`, integration).Scan(&streak); err != nil {
			return err
		}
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
			if err = notifications.Add(ctx, tx, notifications.Notice{UserID: id, WorkspaceID: workspace, Kind: notifications.KindMailboxLoginRefused, Ref: notifications.Ref{Integration: integration}, DedupeKey: fmt.Sprintf("mailbox:%d", streak)}); err != nil {
				return err
			}
		}
		return nil
	})
}
