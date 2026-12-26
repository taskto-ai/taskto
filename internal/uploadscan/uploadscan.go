package uploadscan

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/secretscan"
)

type Setting struct {
	Mode  string   `json:"mode"`
	Kinds []string `json:"kinds"`
}

type Input struct {
	Mode string `json:"mode"`
}

type Service struct{ db *sql.DB }

func New(db *sql.DB) *Service { return &Service{db: db} }

func kinds() []string {
	all := secretscan.Kinds()
	out := make([]string, len(all))
	for i, k := range all {
		out[i] = string(k)
	}
	return out
}

func (s *Service) Mode(ctx context.Context, workspace int64) (secretscan.Mode, error) {
	return ModeIn(ctx, s.db, workspace)
}

type rowReader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func ModeIn(ctx context.Context, q rowReader, workspace int64) (secretscan.Mode, error) {
	var raw string
	if err := q.QueryRowContext(ctx, `SELECT upload_secret_scan FROM workspaces WHERE id = ?`, workspace).Scan(&raw); err != nil {
		return secretscan.Off, err
	}
	mode, ok := secretscan.ParseMode(raw)
	if !ok {
		return secretscan.Off, errors.New("uploadscan: the stored mode is not one of off, warn or block")
	}
	return mode, nil
}

func (s *Service) Get(ctx context.Context, workspace int64) (Setting, error) {
	mode, err := s.Mode(ctx, workspace)
	if err != nil {
		return Setting{}, err
	}
	return Setting{Mode: string(mode), Kinds: kinds()}, nil
}

func (s *Service) Set(ctx context.Context, workspace, actor int64, value string) (Setting, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Setting{}, err
	}
	defer func() { _ = tx.Rollback() }()
	set, err := SetTx(ctx, tx, workspace, actor, value)
	if err != nil {
		return Setting{}, err
	}
	if err := tx.Commit(); err != nil {
		return Setting{}, err
	}
	return set, nil
}

func SetTx(ctx context.Context, tx *sql.Tx, workspace, actor int64, value string) (Setting, error) {
	to, ok := secretscan.ParseMode(value)
	if !ok {
		return Setting{}, apierr.New(http.StatusBadRequest, apierr.CodeUploadScanInvalid, `the mode is "off", "warn" or "block"`)
	}
	role, member, err := auth.MemberRole(ctx, tx, workspace, actor)
	if err != nil {
		return Setting{}, err
	}
	if !member || role != auth.RoleAdmin {
		return Setting{}, apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT upload_secret_scan FROM workspaces WHERE id = ?`, workspace).Scan(&raw); err != nil {
		return Setting{}, err
	}
	if raw != string(to) {
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET upload_secret_scan = ? WHERE id = ?`, string(to), workspace); err != nil {
			return Setting{}, err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Workspace: workspace, Actor: actor, Action: audit.UploadScanChanged, TargetType: audit.TargetWorkspace, Target: workspace,
			Details: audit.Details{"from": raw, "to": string(to)},
		}); err != nil {
			return Setting{}, err
		}
	}
	return Setting{Mode: string(to), Kinds: kinds()}, nil
}
