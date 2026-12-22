package agentactivity

import (
	"context"
	"database/sql"
	"errors"
)

type Notice struct {
	ByName        bool  `json:"by_name"`
	RetentionDays int   `json:"retention_days"`
	Version       int64 `json:"version"`
	Due           bool  `json:"due"`
}

type NoticeSeen struct {
	Version int64 `json:"version"`
}

func readNotice(ctx context.Context, tx *sql.Tx, workspace, user int64) (Notice, error) {
	n := Notice{RetentionDays: retentionDays}
	err := tx.QueryRowContext(ctx, `SELECT w.agent_activity_by_name, w.agent_activity_notice, m.agent_activity_notice_seen <> w.agent_activity_notice
		FROM workspaces w JOIN memberships m ON m.workspace_id = w.id WHERE w.id = ? AND m.user_id = ?`, workspace, user).Scan(&n.ByName, &n.Version, &n.Due)
	if errors.Is(err, sql.ErrNoRows) {
		return Notice{}, ErrNotMember
	}
	return n, err
}

func (s *Service) Notice(ctx context.Context, workspace, user int64) (Notice, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Notice{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return readNotice(ctx, tx, workspace, user)
}

func (s *Service) AcknowledgeNotice(ctx context.Context, workspace, user, version int64) (Notice, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Notice{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET agent_activity_notice_seen = ?
		WHERE workspace_id = ? AND user_id = ? AND ? = (SELECT agent_activity_notice FROM workspaces WHERE id = ?)`,
		version, workspace, user, version, workspace); err != nil {
		return Notice{}, err
	}
	n, err := readNotice(ctx, tx, workspace, user)
	if err != nil {
		return Notice{}, err
	}
	return n, tx.Commit()
}
