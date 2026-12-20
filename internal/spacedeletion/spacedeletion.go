package spacedeletion

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/access"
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
	ID              int64   `json:"id"`
	SpaceID         int64   `json:"space_id"`
	SpaceGeneration int64   `json:"space_generation"`
	State           string  `json:"state"`
	WasArchived     bool    `json:"was_archived"`
	RequestedAt     string  `json:"requested_at"`
	RequestedBy     *Person `json:"requested_by"`
	PurgeAfter      string  `json:"purge_after"`
	CancelledAt     *string `json:"cancelled_at"`
	CancelledBy     *Person `json:"cancelled_by"`
	PurgeBlocked    *string `json:"purge_blocked"`
	PurgeCheckedAt  *string `json:"purge_checked_at"`
}

type Request struct {
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

type Service struct {
	db     *sql.DB
	spaces *access.Checker
	grace  time.Duration
	now    func() time.Time
}

func New(db *sql.DB, spaces *access.Checker, grace time.Duration) *Service {
	if grace <= 0 {
		grace = config.Config{}.SpaceDeletionGrace()
	}
	return &Service{db: db, spaces: spaces, grace: grace, now: time.Now}
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const selectDeletion = `SELECT d.id, d.space_id, d.space_generation, d.state, d.was_archived, d.requested_at, d.requested_by, ru.name,
		d.purge_after, d.cancelled_at, d.cancelled_by, cu.name, d.purge_blocked, d.purge_checked_at
	FROM space_deletions d
	LEFT JOIN users ru ON ru.id = d.requested_by
	LEFT JOIN users cu ON cu.id = d.cancelled_by`

func scan(row *sql.Row) (Deletion, error) {
	var d Deletion
	var requestedBy, cancelledBy sql.NullInt64
	var requestedName, cancelledName sql.NullString
	if err := row.Scan(&d.ID, &d.SpaceID, &d.SpaceGeneration, &d.State, &d.WasArchived, &d.RequestedAt, &requestedBy, &requestedName,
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

func (s *Service) Current(ctx context.Context, workspace, space int64) (Deletion, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Deletion{}, err
	}
	defer func() { _ = tx.Rollback() }()
	d, err := scan(tx.QueryRowContext(ctx, selectDeletion+` WHERE d.workspace_id = ? AND d.space_id = ?
		AND d.space_generation = (SELECT generation FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared')
		ORDER BY d.id DESC LIMIT 1`, workspace, space, space, workspace))
	if errors.Is(err, sql.ErrNoRows) {
		return Deletion{}, notFound()
	}
	return d, err
}

func (s *Service) RequestTx(ctx context.Context, tx *sql.Tx, workspace, actor, space int64, in Request) (Deletion, error) {
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Deletion{}, err
	}
	var name string
	var generation int64
	var archived bool
	err := tx.QueryRowContext(ctx, `SELECT name, generation, archived_at IS NOT NULL FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared'`,
		space, workspace).Scan(&name, &generation, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return Deletion{}, apierr.New(http.StatusNotFound, apierr.CodeSpaceNotFound, "shared space not found")
	}
	if err != nil {
		return Deletion{}, err
	}
	if in.Generation != generation {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeSpaceDeletionGeneration, "this is not the shared space that was meant: it was removed and its number used again")
	}
	if in.Name != name {
		return Deletion{}, apierr.New(http.StatusBadRequest, apierr.CodeSpaceDeletionName, "the name typed is not the name of this shared space")
	}
	pending, err := pendingIn(ctx, tx, space, generation)
	if err != nil {
		return Deletion{}, err
	}
	if pending {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeSpaceDeletionPending, "the deletion of this shared space is requested already")
	}
	held, err := legalholds.SpaceHeld(ctx, tx, workspace, space, generation)
	if err != nil {
		return Deletion{}, err
	}
	if held {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeSpaceDeletionHeld, "a legal hold covers this shared space: it can't be deleted while the hold is in force")
	}
	now := s.now()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_by, requested_at, purge_after)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		workspace, space, generation, archived, actor, retention.Stamp(now), retention.Stamp(now.Add(s.grace))).Scan(&id)
	if err != nil {
		return Deletion{}, err
	}
	if err := s.spaces.SetArchivedTx(ctx, tx, workspace, space, true); err != nil {
		return Deletion{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.SpaceDeletionRequested, TargetType: audit.TargetSpace, Target: space,
		Details: audit.Details{"purge_days": int(s.grace / (24 * time.Hour))},
	}); err != nil {
		return Deletion{}, err
	}
	return load(ctx, tx, id)
}

func (s *Service) CancelTx(ctx context.Context, tx *sql.Tx, workspace, actor, space int64) (Deletion, error) {
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Deletion{}, err
	}
	var id int64
	var wasArchived bool
	var state string
	err := tx.QueryRowContext(ctx, `SELECT d.id, d.was_archived, d.state FROM space_deletions d JOIN spaces s ON s.id = d.space_id AND s.generation = d.space_generation
		WHERE d.workspace_id = ? AND d.space_id = ? AND d.state IN (?, ?)`, workspace, space, StateRequested, StatePurging).Scan(&id, &wasArchived, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return Deletion{}, notFound()
	}
	if err != nil {
		return Deletion{}, err
	}
	if state == StatePurging {
		return Deletion{}, apierr.New(http.StatusConflict, apierr.CodeSpaceDeletionPurging, "the purge of this shared space has started: it can't be cancelled")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE space_deletions SET state = ?, cancelled_at = ?, cancelled_by = ? WHERE id = ? AND state = ?`,
		StateCancelled, retention.Stamp(s.now()), actor, id, StateRequested); err != nil {
		return Deletion{}, err
	}
	if !wasArchived {
		if err := s.spaces.SetArchivedTx(ctx, tx, workspace, space, false); err != nil {
			return Deletion{}, err
		}
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.SpaceDeletionCancelled, TargetType: audit.TargetSpace, Target: space,
	}); err != nil {
		return Deletion{}, err
	}
	return load(ctx, tx, id)
}

func pendingIn(ctx context.Context, q querier, space, generation int64) (bool, error) {
	var pending bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM space_deletions WHERE space_id = ? AND space_generation = ? AND state IN (?, ?))`,
		space, generation, StateRequested, StatePurging).Scan(&pending)
	return pending, err
}

func load(ctx context.Context, q querier, id int64) (Deletion, error) {
	return scan(q.QueryRowContext(ctx, selectDeletion+` WHERE d.id = ?`, id))
}

func notFound() error {
	return apierr.New(http.StatusNotFound, apierr.CodeSpaceDeletionNotFound, "no deletion of this shared space is requested")
}

func mustAdmin(ctx context.Context, q querier, workspace, actor int64) error {
	role, member, err := auth.MemberRole(ctx, q, workspace, actor)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	return nil
}
