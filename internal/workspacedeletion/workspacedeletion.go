package workspacedeletion

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/retention"
)

const (
	StateRequested = "requested"
	StatePurging   = "purging"
	StateCancelled = "cancelled"
	StatePurged    = "purged"
)

type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Deletion struct {
	ID                 int64   `json:"id"`
	WorkspaceID        int64   `json:"workspace_id"`
	WorkspaceCreatedAt string  `json:"workspace_created_at"`
	State              string  `json:"state"`
	RequestedAt        string  `json:"requested_at"`
	RequestedBy        *Person `json:"requested_by"`
	PurgeAfter         string  `json:"purge_after"`
	CancelledAt        *string `json:"cancelled_at"`
	CancelledBy        *Person `json:"cancelled_by"`
	PurgeBlocked       *string `json:"purge_blocked"`
	PurgeCheckedAt     *string `json:"purge_checked_at"`
}

type Request struct {
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
}

type Service struct {
	db       *sql.DB
	grace    time.Duration
	now      func() time.Time
	endSpace func(space int64)
	endWork  func(workspace int64)
}

func New(db *sql.DB, grace time.Duration) *Service {
	if grace <= 0 {
		grace = config.Config{}.SpaceDeletionGrace()
	}
	return &Service{db: db, grace: grace, now: time.Now}
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) OnSuspended(endSpace func(space int64)) *Service {
	s.endSpace = endSpace
	return s
}

func (s *Service) OnSuspendedWorkspace(end func(workspace int64)) *Service {
	s.endWork = end
	return s
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const selectDeletion = `SELECT d.id, d.workspace_id, d.workspace_created_at, d.state, d.requested_at, d.requested_by, ru.name,
		d.purge_after, d.cancelled_at, d.cancelled_by, cu.name, d.purge_blocked, d.purge_checked_at
	FROM workspace_deletions d
	LEFT JOIN users ru ON ru.id = d.requested_by
	LEFT JOIN users cu ON cu.id = d.cancelled_by`

func scan(row *sql.Row) (Deletion, error) {
	var d Deletion
	var requestedBy, cancelledBy sql.NullInt64
	var requestedName, cancelledName sql.NullString
	if err := row.Scan(&d.ID, &d.WorkspaceID, &d.WorkspaceCreatedAt, &d.State, &d.RequestedAt, &requestedBy, &requestedName,
		&d.PurgeAfter, &d.CancelledAt, &cancelledBy, &cancelledName, &d.PurgeBlocked, &d.PurgeCheckedAt); err != nil {
		return Deletion{}, err
	}
	if requestedBy.Valid {
		d.RequestedBy = &Person{ID: requestedBy.Int64, Name: requestedName.String}
	}
	if cancelledBy.Valid {
		d.CancelledBy = &Person{ID: cancelledBy.Int64, Name: cancelledName.String}
	}
	return d, nil
}

func (s *Service) Current(ctx context.Context, workspace int64) (Deletion, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Deletion{}, err
	}
	defer func() { _ = tx.Rollback() }()
	d, err := scan(tx.QueryRowContext(ctx, selectDeletion+` WHERE d.workspace_id = ?
		AND d.workspace_created_at = (SELECT created_at FROM workspaces WHERE id = ?)
		ORDER BY d.id DESC LIMIT 1`, workspace, workspace))
	if errors.Is(err, sql.ErrNoRows) {
		return Deletion{}, notFound()
	}
	return d, err
}

type target struct {
	name      string
	createdAt string
	setup     bool
}

func (s *Service) RequestTx(ctx context.Context, tx *sql.Tx, actor, workspace int64, in Request) (Deletion, error) {
	if err := mustBeOperator(ctx, tx, actor); err != nil {
		return Deletion{}, err
	}
	t, err := lookup(ctx, tx, workspace)
	if err != nil {
		return Deletion{}, err
	}
	if t.setup {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeWorkspaceDeletionSetup, "the workspace the server was set up with can't be deleted")
	}
	if in.CreatedAt != t.createdAt {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeWorkspaceDeletionIdentity, "this is not the workspace that was meant: it was removed and its number used again")
	}
	if in.Name != t.name {
		return Deletion{}, apierr.New(http.StatusBadRequest, apierr.CodeWorkspaceDeletionName, "the name typed is not the name of this workspace")
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_deletions WHERE workspace_id = ? AND state IN (?, ?))`,
		workspace, StateRequested, StatePurging).Scan(&pending); err != nil {
		return Deletion{}, err
	}
	if pending {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeWorkspaceDeletionPending, "the deletion of this workspace is requested already")
	}
	held, err := legalholds.WorkspaceHeld(ctx, tx, workspace)
	if err != nil {
		return Deletion{}, err
	}
	if held {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeWorkspaceDeletionHeld, "a legal hold is in force in this workspace: it can't be deleted until every hold is released")
	}
	now := s.now()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
		VALUES (?, ?, ?, ?, ?) RETURNING id`,
		workspace, t.createdAt, actor, retention.Stamp(now), retention.Stamp(now.Add(s.grace))).Scan(&id)
	if err != nil {
		return Deletion{}, err
	}
	if err := recordIn(ctx, tx, audit.WorkspaceDeletionRequested, actor, workspace, t.createdAt); err != nil {
		return Deletion{}, err
	}
	return load(ctx, tx, id)
}

func (s *Service) CancelTx(ctx context.Context, tx *sql.Tx, actor, workspace int64) (Deletion, error) {
	if err := mustBeOperator(ctx, tx, actor); err != nil {
		return Deletion{}, err
	}
	var id int64
	var state, createdAt string
	err := tx.QueryRowContext(ctx, `SELECT d.id, d.state, d.workspace_created_at FROM workspace_deletions d
		JOIN workspaces w ON w.id = d.workspace_id AND w.created_at = d.workspace_created_at
		WHERE d.workspace_id = ? AND d.state IN (?, ?)`, workspace, StateRequested, StatePurging).Scan(&id, &state, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Deletion{}, notFound()
	}
	if err != nil {
		return Deletion{}, err
	}
	if state == StatePurging {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeWorkspaceDeletionPurging, "the purge of this workspace has started: it can't be cancelled")
	}
	res, err := tx.ExecContext(ctx, `UPDATE workspace_deletions SET state = ?, cancelled_at = ?, cancelled_by = ? WHERE id = ? AND state = ?`,
		StateCancelled, retention.Stamp(s.now()), actor, id, StateRequested)
	if err != nil {
		return Deletion{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Deletion{}, err
	} else if n != 1 {
		return Deletion{}, notFound()
	}
	if err := recordIn(ctx, tx, audit.WorkspaceDeletionCancelled, actor, workspace, createdAt); err != nil {
		return Deletion{}, err
	}
	return load(ctx, tx, id)
}

func (s *Service) endStreams(ctx context.Context, workspace int64) {
	if s.endWork != nil {
		s.endWork(workspace)
	}
	if s.endSpace == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM spaces WHERE workspace_id = ?`, workspace)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	var spaces []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return
		}
		spaces = append(spaces, id)
	}
	for _, id := range spaces {
		s.endSpace(id)
	}
}

func recordIn(ctx context.Context, tx *sql.Tx, action string, actor, workspace int64, createdAt string) error {
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{
		Workspace: setup, Actor: actor, Action: action, TargetType: audit.TargetWorkspace, Target: workspace, TargetCreated: createdAt,
	})
}

func lookup(ctx context.Context, q querier, workspace int64) (target, error) {
	var t target
	err := q.QueryRowContext(ctx, `SELECT name, created_at, is_setup FROM workspaces WHERE id = ?`, workspace).Scan(&t.name, &t.createdAt, &t.setup)
	if errors.Is(err, sql.ErrNoRows) {
		return target{}, apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
	}
	return t, err
}

func load(ctx context.Context, q querier, id int64) (Deletion, error) {
	return scan(q.QueryRowContext(ctx, selectDeletion+` WHERE d.id = ?`, id))
}

func notFound() error {
	return apierr.New(http.StatusNotFound, apierr.CodeWorkspaceDeletionNotFound, "no deletion of this workspace is requested")
}

func mustBeOperator(ctx context.Context, q querier, actor int64) error {
	var operator bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m
		JOIN workspaces w ON w.id = m.workspace_id AND w.is_setup = 1
		JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
		WHERE m.user_id = ? AND m.role = ?)`, actor, auth.RoleAdmin).Scan(&operator)
	if err != nil {
		return err
	}
	if !operator {
		return apierr.New(http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
	}
	return nil
}
