package agentactivity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
)

const (
	retentionDays = 400
	dayFormat     = "2006-01-02"
	maxNameLength = 128

	kindTool   = "tool"
	kindDenial = "denial"
)

var errInvalid = errors.New("agentactivity: invalid counter")

type Service struct {
	db  *sql.DB
	now func() time.Time
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) ToolCall(ctx context.Context, workspace, user int64, tool string) error {
	if len(tool) < 1 || len(tool) > maxNameLength {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kindTool, tool)
}

func (s *Service) Denial(ctx context.Context, workspace, user int64, rule agentpolicy.Reason) error {
	if !slices.Contains(agentpolicy.Reasons(), rule) {
		return errInvalid
	}
	return s.count(ctx, workspace, user, kindDenial, string(rule))
}

func (s *Service) count(ctx context.Context, workspace, user int64, kind, name string) error {
	if workspace < 1 || user < 1 {
		return errInvalid
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, ?, ?, 1)
		ON CONFLICT (user_id, workspace_id, day, kind, name) DO UPDATE SET count = CASE WHEN count >= 9223372036854775807 THEN count ELSE count + 1 END`,
		user, workspace, now.Format(dayFormat), kind, name); err != nil {
		return fmt.Errorf("count agent activity: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_activity_daily WHERE user_id = ? AND day < ?`, user, now.AddDate(0, 0, -retentionDays).Format(dayFormat)); err != nil {
		return fmt.Errorf("prune agent activity: %w", err)
	}
	return tx.Commit()
}
