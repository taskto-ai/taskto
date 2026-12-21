package access

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type Member struct {
	auth.User
	Role    Role   `json:"role"`
	AddedAt string `json:"added_at"`
}

var (
	errNotWorkspaceMember = errors.New("not a member of this workspace")
	errAlreadyMember      = errors.New("already a member of this space")
	errMemberNotFound     = errors.New("not a member of this space")
)

const timeFormat = "2006-01-02T15:04:05.000Z"

func (c *Checker) write(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if rbErr := tx.Rollback(); !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, rbErr)
			}
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Checker) createShared(ctx context.Context, workspaceID, creatorID int64, name string) (int64, error) {
	var id int64
	err := c.write(ctx, func(tx *sql.Tx) (err error) {
		id, _, err = c.CreateSharedTx(ctx, tx, workspaceID, creatorID, name)
		return err
	})
	return id, err
}

func (c *Checker) CreateSharedTx(ctx context.Context, tx *sql.Tx, workspaceID, creatorID int64, name string) (id, generation int64, err error) {
	name, nameErr := validSpaceName(name)
	if nameErr != nil {
		return 0, 0, nameErr
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?)`,
		workspaceID, name)
	if err != nil {
		return 0, 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, ?)`,
		id, creatorID, RoleEditor); err != nil {
		return 0, 0, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ?`, id).Scan(&generation); err != nil {
		return 0, 0, err
	}
	err = audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Actor: creatorID, Action: audit.SpaceCreated,
		TargetType: audit.TargetSpace, Target: id})
	return id, generation, err
}

func (c *Checker) updateShared(ctx context.Context, workspaceID, spaceID int64, name *string, archived, offline *bool) error {
	var archivedAt any
	if archived != nil {
		archivedAt = ""
		if *archived {
			archivedAt = time.Now().UTC().Format(timeFormat)
		}
	}
	return c.write(ctx, func(tx *sql.Tx) error {
		if archived != nil && !*archived {
			locked, err := deletionPending(ctx, tx, spaceID)
			if err != nil {
				return err
			}
			if locked {
				return errDeletionPending
			}
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE spaces SET
				name = coalesce(?, name),
				archived_at = CASE WHEN ? IS NULL THEN archived_at
				                   WHEN ? = '' THEN NULL
				                   ELSE coalesce(archived_at, ?) END,
				offline_downloads = coalesce(?, offline_downloads)
			WHERE id = ? AND kind = 'shared'`, name, archivedAt, archivedAt, archivedAt, offline, spaceID)
		if err != nil {
			return err
		}
		if err := mustAffect(res, ErrNotFound); err != nil {
			return err
		}
		if archived != nil {
			if err := c.archiveChanged(ctx, tx, spaceID, *archived); err != nil {
				return err
			}
		}
		details := audit.Details{}
		var fields []string
		if name != nil {
			fields = append(fields, "name")
		}
		if archived != nil {
			fields, details["archived"] = append(fields, "archived"), *archived
		}
		if offline != nil {
			fields, details["offline_downloads"] = append(fields, "offline_downloads"), *offline
		}
		details["fields"] = fields
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceUpdated,
			TargetType: audit.TargetSpace, Target: spaceID, Details: details})
	})
}

var errDeletionPending = errors.New("a deletion of this space is requested: cancel it before the space is restored")

func deletionPending(ctx context.Context, q Querier, spaceID int64) (bool, error) {
	var pending bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM space_deletions d JOIN spaces s ON s.id = d.space_id AND s.generation = d.space_generation
		WHERE d.space_id = ? AND d.state IN ('requested', 'purging'))`, spaceID).Scan(&pending)
	return pending, err
}

func (c *Checker) archiveChanged(ctx context.Context, tx *sql.Tx, spaceID int64, archived bool) error {
	if archived {
		if _, err := tx.ExecContext(ctx, `DELETE FROM space_access_requests WHERE space_id = ?`, spaceID); err != nil {
			return err
		}
	}
	for _, h := range c.archiveHooks {
		if err := h(ctx, tx, spaceID); err != nil {
			return err
		}
	}
	return nil
}

func (c *Checker) SetArchivedTx(ctx context.Context, tx *sql.Tx, workspaceID, spaceID int64, archived bool) error {
	archivedAt := ""
	if archived {
		archivedAt = time.Now().UTC().Format(timeFormat)
	}
	res, err := tx.ExecContext(ctx, `UPDATE spaces SET archived_at = CASE WHEN ? = '' THEN NULL ELSE coalesce(archived_at, ?) END
		WHERE id = ? AND workspace_id = ? AND kind = 'shared'`, archivedAt, archivedAt, spaceID, workspaceID)
	if err != nil {
		return err
	}
	if err := mustAffect(res, ErrNotFound); err != nil {
		return err
	}
	return c.archiveChanged(ctx, tx, spaceID, archived)
}

func (c *Checker) members(ctx context.Context, spaceID int64) ([]Member, error) {
	return spaceMembers(ctx, c.reads, spaceID, auth.RosterPage{})
}

func spaceMembers(ctx context.Context, q auth.Queryer, spaceID int64, page auth.RosterPage) ([]Member, error) {
	order := "u.name, u.id"
	if page.ByID || page.AfterID > 0 {
		order = "u.id"
	}
	query := `
		SELECT u.id, u.email, u.name, sm.role, sm.created_at
		FROM space_members sm JOIN users u ON u.id = sm.user_id
		WHERE sm.space_id = ? AND u.id > ?
		ORDER BY ` + order
	args := []any{spaceID, max(page.AfterID, 0)}
	if page.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, page.Limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.Email, &m.Name, &m.Role, &m.AddedAt); err != nil {
			return nil, err
		}
		all = append(all, m)
	}
	return all, rows.Err()
}

func (c *Checker) addMember(ctx context.Context, workspaceID, spaceID, userID int64, role Role) error {
	return c.write(ctx, func(tx *sql.Tx) error {
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)`,
			workspaceID, userID).Scan(&member); err != nil {
			return err
		}
		if !member {
			return errNotWorkspaceMember
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, spaceID, userID, role)
		if err != nil {
			return err
		}
		if err := mustAffect(res, errAlreadyMember); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM space_access_requests WHERE space_id = ? AND user_id = ?`, spaceID, userID); err != nil {
			return err
		}
		for _, h := range c.memberHooks {
			if err := h(ctx, tx, spaceID, userID); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberAdded,
			TargetType: audit.TargetSpace, Target: spaceID, Details: audit.Details{"user_id": userID, "role": string(role)}})
	})
}

func (c *Checker) setMemberRole(ctx context.Context, workspaceID, spaceID, userID int64, role Role) error {
	return c.write(ctx, func(tx *sql.Tx) error {
		var from Role
		err := tx.QueryRowContext(ctx, `SELECT role FROM space_members WHERE space_id = ? AND user_id = ?`, spaceID, userID).Scan(&from)
		if errors.Is(err, sql.ErrNoRows) {
			return errMemberNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE space_members SET role = ?, source = 'manual' WHERE space_id = ? AND user_id = ?`,
			role, spaceID, userID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberRoleChanged,
			TargetType: audit.TargetSpace, Target: spaceID,
			Details: audit.Details{"user_id": userID, "from": string(from), "to": string(role)}})
	})
}

func (c *Checker) removeMember(ctx context.Context, workspaceID, spaceID, userID int64) error {
	return c.write(ctx, func(tx *sql.Tx) error {
		var role Role
		err := tx.QueryRowContext(ctx, `DELETE FROM space_members WHERE space_id = ? AND user_id = ? RETURNING role`,
			spaceID, userID).Scan(&role)
		if errors.Is(err, sql.ErrNoRows) {
			return errMemberNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SpaceMemberRemoved,
			TargetType: audit.TargetSpace, Target: spaceID, Details: audit.Details{"user_id": userID, "role": string(role)}})
	})
}

func mustAffect(res sql.Result, none error) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return none
	}
	return nil
}
