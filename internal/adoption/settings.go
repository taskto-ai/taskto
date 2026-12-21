package adoption

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

const (
	DefaultMinGroup   = 5
	MinGroupFloor     = 3
	MaxMinGroup       = 1000
	MinMinutesPerTurn = 1
	MaxMinutesPerTurn = 240
)

var (
	ErrNotAdmin = errors.New("only a workspace admin can change the adoption settings")
	ErrInvalid  = errors.New("the minimum group size is from 3 to 1000 and the minutes per turn are unset or from 1 to 240")
)

type Settings struct {
	MinGroupSize   int64  `json:"min_group_size"`
	MinutesPerTurn *int64 `json:"minutes_per_turn"`
	Version        int64  `json:"version"`
}

type SettingsInput struct {
	MinGroupSize   *int64 `json:"min_group_size"`
	MinutesPerTurn *int64 `json:"minutes_per_turn"`
	Version        *int64 `json:"version"`
}

type SettingsChanged struct {
	Error   string   `json:"error"`
	Code    string   `json:"code"`
	Current Settings `json:"current"`
}

type ChangedError struct{ Current Settings }

func (e *ChangedError) Error() string { return "the adoption settings changed since they were read" }

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func DefaultSettings() Settings {
	return Settings{MinGroupSize: DefaultMinGroup}
}

func (s *Service) Settings(ctx context.Context, workspace int64) (Settings, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Settings{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return readSettings(ctx, tx, workspace)
}

func (s *Service) SetSettings(ctx context.Context, workspace, actor int64, in SettingsInput) (Settings, error) {
	if !validInput(in) {
		return Settings{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Settings{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillAdmin(ctx, tx, workspace, actor); err != nil {
		return Settings{}, err
	}
	current, err := readSettings(ctx, tx, workspace)
	if err != nil {
		return Settings{}, err
	}
	if *in.Version != current.Version {
		return Settings{}, &ChangedError{Current: current}
	}
	if *in.MinGroupSize == current.MinGroupSize && sameMinutes(in.MinutesPerTurn, current.MinutesPerTurn) {
		return current, nil
	}
	next := Settings{MinGroupSize: *in.MinGroupSize, MinutesPerTurn: in.MinutesPerTurn, Version: current.Version + 1}
	if current.Version == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn, version) VALUES (?, ?, ?, 1)`,
			workspace, next.MinGroupSize, next.MinutesPerTurn)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE adoption_settings SET min_group_size = ?, minutes_per_turn = ?, version = ? WHERE workspace_id = ?`,
			next.MinGroupSize, next.MinutesPerTurn, next.Version, workspace)
	}
	if err != nil {
		return Settings{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.AdoptionSettingsChanged, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"min_group_size": next.MinGroupSize, "minutes_per_turn_set": next.MinutesPerTurn != nil},
	}); err != nil {
		return Settings{}, err
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, err
	}
	return next, nil
}

func validInput(in SettingsInput) bool {
	if in.MinGroupSize == nil || in.Version == nil || *in.Version < 0 {
		return false
	}
	if *in.MinGroupSize < MinGroupFloor || *in.MinGroupSize > MaxMinGroup {
		return false
	}
	return in.MinutesPerTurn == nil || (*in.MinutesPerTurn >= MinMinutesPerTurn && *in.MinutesPerTurn <= MaxMinutesPerTurn)
}

func sameMinutes(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func readSettings(ctx context.Context, q querier, workspace int64) (Settings, error) {
	var out Settings
	var minutes sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT min_group_size, minutes_per_turn, version FROM adoption_settings WHERE workspace_id = ?`, workspace).
		Scan(&out.MinGroupSize, &minutes, &out.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	if minutes.Valid {
		out.MinutesPerTurn = &minutes.Int64
	}
	return out, nil
}

func stillAdmin(ctx context.Context, q querier, workspace, actor int64) error {
	var role string
	err := q.QueryRowContext(ctx, `SELECT m.role FROM memberships m JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
		WHERE m.workspace_id = ? AND m.user_id = ?`, workspace, actor).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && role != "admin") {
		return ErrNotAdmin
	}
	return err
}
