package agentactivity

import (
	"context"
	"database/sql"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type Settings struct {
	ByName bool `json:"by_name"`
}

type SettingsInput struct {
	ByName      *bool `json:"by_name"`
	MembersTold bool  `json:"members_told"`
}

var ErrByNameMissing = apierr.New(http.StatusBadRequest, apierr.CodeAgentActivityByNameMissing, "by_name must be true or false")

var ErrMembersNotTold = apierr.New(http.StatusBadRequest, apierr.CodeAgentActivityMembersNotTold, "confirm that the members of this workspace were told before showing their agent activity by name")

func readByName(ctx context.Context, tx *sql.Tx, workspace int64) (bool, error) {
	var on bool
	err := tx.QueryRowContext(ctx, `SELECT agent_activity_by_name FROM workspaces WHERE id = ?`, workspace).Scan(&on)
	return on, err
}

func requireAdmin(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
	role, member, err := auth.MemberRole(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	return nil
}

func (s *Service) Settings(ctx context.Context, workspace, admin int64) (Settings, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Settings{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireAdmin(ctx, tx, workspace, admin); err != nil {
		return Settings{}, err
	}
	on, err := readByName(ctx, tx, workspace)
	return Settings{ByName: on}, err
}

func (s *Service) SetSettings(ctx context.Context, workspace, admin int64, in SettingsInput) (Settings, error) {
	if in.ByName == nil {
		return Settings{}, ErrByNameMissing
	}
	want := *in.ByName
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Settings{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireAdmin(ctx, tx, workspace, admin); err != nil {
		return Settings{}, err
	}
	on, err := readByName(ctx, tx, workspace)
	if err != nil {
		return Settings{}, err
	}
	if on == want {
		return Settings{ByName: on}, nil
	}
	if want && !in.MembersTold {
		return Settings{}, ErrMembersNotTold
	}
	if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET agent_activity_by_name = ?, agent_activity_notice = agent_activity_notice + 1 WHERE id = ?`, want, workspace); err != nil {
		return Settings{}, err
	}
	details := audit.Details{"by_name": want}
	if want {
		details["members_told"] = true
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: admin, Action: audit.AgentActivityByNameChanged,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: details,
	}); err != nil {
		return Settings{}, err
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, err
	}
	return Settings{ByName: want}, nil
}
