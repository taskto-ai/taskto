package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/access"
)

const (
	MaxHistory = 200
	MaxListed  = 1000
)

type Record struct {
	ID       int64          `json:"id"`
	Revision int64          `json:"revision"`
	Data     map[string]any `json:"data" apitypes:"json,nonnull"`

	CreatedAt     string  `json:"created_at"`
	CreatedBy     *Author `json:"created_by"`
	CreatedAction string  `json:"created_action,omitempty"`
	UpdatedAt     string  `json:"updated_at"`
	UpdatedBy     *Author `json:"updated_by"`
	UpdatedAction string  `json:"updated_action,omitempty"`
	DeletedAt     *string `json:"deleted_at"`
	DeletedBy     *Author `json:"deleted_by"`
	DeletedAction string  `json:"deleted_action,omitempty"`
}

type Version struct {
	Revision  int64          `json:"revision"`
	Operation string         `json:"operation"`
	Data      map[string]any `json:"data" apitypes:"json,nonnull"`
	At        string         `json:"at"`
	By        *Author        `json:"by"`
	Action    string         `json:"action,omitempty"`
	Synthetic bool           `json:"synthetic,omitempty"`
}

type History struct {
	Record    Record    `json:"record"`
	History   []Version `json:"history" apitypes:"nonnull"`
	Truncated bool      `json:"truncated"`

	Restorable bool `json:"restorable"`
}

type Records struct {
	Records   []Record `json:"records"`
	Truncated bool     `json:"truncated"`
}

const (
	recordColumns = `
	SELECT r.id, r.revision, r.data, r.created_by,
		r.created_at, coalesce(cu.name, ''), r.created_by_agent, r.created_via, coalesce(r.created_action, ''), r.created_system, r.created_publication, coalesce(cp.title, ''),
		r.updated_at, r.updated_by, coalesce(uu.name, ''), r.updated_by_agent, r.updated_via, coalesce(r.updated_action, ''), r.updated_system, r.updated_agent_effect,
		r.deleted_at, r.deleted_by, coalesce(du.name, ''), r.deleted_by_agent, r.deleted_via, coalesce(r.deleted_action, '')`
	recordFrom = `
	FROM app_rows r
	LEFT JOIN publications cp ON cp.id = r.created_publication
	LEFT JOIN users cu ON cu.id = r.created_by
	LEFT JOIN users uu ON uu.id = r.updated_by
	LEFT JOIN users du ON du.id = r.deleted_by`
	recordSelect = recordColumns + recordFrom
)

func scanRecord(row scanner, def Definition) (Record, sql.NullInt64, error) {
	var rec Record
	var creator, updater, deleter, updatedAgentEffect, createdPublication sql.NullInt64
	var data, createdName, updatedName, deletedName, publicationTitle string
	var createdAgent, updatedAgent, deletedAgent bool
	var createdVia, updatedVia, deletedVia, createdSystem, updatedSystem sql.NullString
	if err := row.Scan(&rec.ID, &rec.Revision, &data, &creator,
		&rec.CreatedAt, &createdName, &createdAgent, &createdVia, &rec.CreatedAction, &createdSystem, &createdPublication, &publicationTitle,
		&rec.UpdatedAt, &updater, &updatedName, &updatedAgent, &updatedVia, &rec.UpdatedAction, &updatedSystem, &updatedAgentEffect,
		&rec.DeletedAt, &deleter, &deletedName, &deletedAgent, &deletedVia, &rec.DeletedAction); err != nil {
		return Record{}, sql.NullInt64{}, err
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		return Record{}, sql.NullInt64{}, fmt.Errorf("row %d: %w", rec.ID, err)
	}
	rec.Data = declared(def, fields)
	rec.CreatedBy = authorOrSystem(creator, createdName, createdAgent, createdVia, createdSystem, sql.NullInt64{})
	if createdPublication.Valid {
		rec.CreatedBy = publicationAuthor(createdPublication.Int64, publicationTitle)
	}
	rec.UpdatedBy = authorOrSystem(updater, updatedName, updatedAgent, updatedVia, updatedSystem, updatedAgentEffect)
	if rec.Revision == 1 && createdPublication.Valid {
		rec.UpdatedBy = rec.CreatedBy
	}
	rec.DeletedBy = author(deleter, deletedName, deletedAgent, deletedVia)
	return rec, creator, nil
}

func (s *Service) readableRecords(ctx context.Context, sp access.Space, a Actor, appID int64) (visibility, Definition, error) {
	if err := may(sp, access.Read); err != nil {
		return visibility{}, Definition{}, err
	}
	acc, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return visibility{}, Definition{}, err
	}
	if acc.ReadRecords == access.ScopeNone {
		return visibility{}, Definition{}, forbidden(capReadRecords)
	}
	ap, err := app(ctx, s.db, sp.ID, appID)
	if err != nil {
		return visibility{}, Definition{}, err
	}
	var def Definition
	if ap.liveDef != nil {
		def = *ap.liveDef
	}
	return readable(acc, a.UserID), def, nil
}

func (s *Service) recordHistory(ctx context.Context, sp access.Space, a Actor, appID, id int64) (History, error) {
	v, def, err := s.readableRecords(ctx, sp, a, appID)
	if err != nil {
		return History{}, err
	}
	rec, creator, err := scanRecord(s.db.QueryRowContext(ctx, recordSelect+` WHERE r.id = ? AND r.app_id = ?`, id, appID), def)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !v.sees(creator)) {
		return History{}, ErrNotFound
	}
	if err != nil {
		return History{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT h.revision, h.operation, h.data, h.at, h.actor, coalesce(u.name, ''), h.actor_agent, h.actor_via, coalesce(h.action, ''), h.synthetic, h.actor_system, h.actor_agent_effect, h.actor_publication, coalesce(p.title, '')
		FROM app_row_history h LEFT JOIN users u ON u.id = h.actor LEFT JOIN publications p ON p.id = h.actor_publication
		WHERE h.row_id = ? AND h.app_id = ?
		ORDER BY h.revision DESC LIMIT ?`, id, appID, MaxHistory+1)
	if err != nil {
		return History{}, err
	}
	defer rows.Close()
	out := History{Record: rec, History: []Version{}}
	if rec.DeletedAt != nil {
		if out.Restorable, err = s.restorableBy(ctx, sp, a, appID, creator); err != nil {
			return History{}, err
		}
	}
	for rows.Next() {
		var ver Version
		var data, name, publicationTitle string
		var actor, agentEffect, publication sql.NullInt64
		var agent bool
		var via, system sql.NullString
		if err := rows.Scan(&ver.Revision, &ver.Operation, &data, &ver.At, &actor, &name, &agent, &via, &ver.Action, &ver.Synthetic, &system, &agentEffect, &publication, &publicationTitle); err != nil {
			return History{}, err
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(data), &fields); err != nil {
			return History{}, fmt.Errorf("row %d revision %d: %w", id, ver.Revision, err)
		}
		ver.Data = declared(def, fields)
		ver.By = authorOrSystem(actor, name, agent, via, system, agentEffect)
		if publication.Valid {
			ver.By = publicationAuthor(publication.Int64, publicationTitle)
		}
		out.History = append(out.History, ver)
	}
	if err := rows.Err(); err != nil {
		return History{}, err
	}
	if len(out.History) > MaxHistory {
		out.History, out.Truncated = out.History[:MaxHistory], true
	}
	return out, nil
}

func (s *Service) listRecords(ctx context.Context, sp access.Space, a Actor, appID int64, deleted bool) (Records, error) {
	v, def, err := s.readableRecords(ctx, sp, a, appID)
	if err != nil {
		return Records{}, err
	}
	query, order := recordSelect+` WHERE r.app_id = ? AND r.deleted_at IS NULL`, ` ORDER BY r.updated_at DESC, r.id DESC LIMIT ?`
	if deleted {
		query, order = recordSelect+` WHERE r.app_id = ? AND r.deleted_at IS NOT NULL`, ` ORDER BY r.deleted_at DESC, r.id DESC LIMIT ?`
	}
	args := []any{appID}
	if v.scope == access.ScopeOwn {
		query += ` AND r.created_by = ?`
		args = append(args, v.user)
	}
	rows, err := s.db.QueryContext(ctx, query+order, append(args, MaxListed+1)...)
	if err != nil {
		return Records{}, err
	}
	defer rows.Close()
	out := Records{Records: []Record{}}
	for rows.Next() {
		rec, _, err := scanRecord(rows, def)
		if err != nil {
			return Records{}, err
		}
		out.Records = append(out.Records, rec)
	}
	if err := rows.Err(); err != nil {
		return Records{}, err
	}
	if len(out.Records) > MaxListed {
		out.Records, out.Truncated = out.Records[:MaxListed], true
	}
	return out, nil
}

func restoreScope(acc access.AppAccess, userID int64) (visibility, error) {
	if acc.ModifyRecords == access.ScopeNone {
		return visibility{}, forbidden(capModifyRecords)
	}
	return visibility{scope: acc.ModifyRecords, user: userID}, nil
}

func restorePublished(ctx context.Context, q queryer, spaceID, appID int64) (Definition, error) {
	ap, err := launchable(ctx, q, spaceID, appID)
	if err != nil {
		return Definition{}, err
	}
	if ap.liveDef == nil {
		return Definition{}, ErrNotPublished
	}
	return *ap.liveDef, nil
}

func refusedRestore(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrReadOnly) ||
		errors.Is(err, ErrOffline) || errors.Is(err, ErrNotPublished)
}

func (s *Service) restorableBy(ctx context.Context, sp access.Space, a Actor, appID int64, creator sql.NullInt64) (bool, error) {
	var modify visibility
	acc, err := s.recheckApp(ctx, a, sp.ID, appID)
	if err == nil {
		modify, err = restoreScope(acc, a.UserID)
	}
	if err == nil && !modify.sees(creator) {
		err = ErrNotFound
	}
	if err == nil {
		_, err = restorePublished(ctx, s.db, sp.ID, appID)
	}
	if refusedRestore(err) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) restoreRecord(ctx context.Context, sp access.Space, a Actor, appID, id int64, expected *int64) (Record, error) {
	if err := may(sp, access.Write); err != nil {
		return Record{}, err
	}
	if expected != nil && *expected < 1 {
		return Record{}, invalidf("expected_revision is a revision, from 1")
	}
	var restored Record
	err := s.write(ctx, func(tx *sql.Tx) error {
		acc, err := s.recheckApp(ctx, a, sp.ID, appID)
		if err != nil {
			return err
		}
		modify, err := restoreScope(acc, a.UserID)
		if err != nil {
			return err
		}
		def, err := restorePublished(ctx, tx, sp.ID, appID)
		if err != nil {
			return err
		}
		var data string
		var revision int64
		var creator sql.NullInt64
		var deletedAt sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT data, revision, created_by, deleted_at FROM app_rows WHERE id = ? AND app_id = ?`, id, appID).
			Scan(&data, &revision, &creator, &deletedAt)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !modify.sees(creator)) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(data), &fields); err != nil {
			return err
		}
		if !deletedAt.Valid || (expected != nil && *expected != revision) {
			e := &conflictError{id: id}
			if !deletedAt.Valid && readable(acc, a.UserID).sees(creator) {
				e.current = item(def, Row{ID: id, Revision: revision, Data: fields})
			}
			return e
		}
		if err := def.Collection.Fits(fields); err != nil {
			return err
		}
		var count, size int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(length(CAST(data AS BLOB))), 0) FROM app_rows WHERE app_id = ? AND deleted_at IS NULL`, appID).
			Scan(&count, &size); err != nil {
			return err
		}
		if count >= MaxRows || size+len(data) > MaxDataSize {
			return appFull(fmt.Sprintf("an app holds at most %d rows and %d MiB", MaxRows, MaxDataSize>>20))
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `
			UPDATE app_rows SET revision = ?, deleted_at = NULL, deleted_by = NULL, deleted_by_agent = 0, deleted_via = NULL, deleted_action = NULL,
				updated_at = ?, updated_by = ?, updated_by_agent = ?, updated_via = ?, updated_action = NULL, updated_system = NULL, updated_agent_effect = NULL
			WHERE id = ? AND app_id = ?`,
			revision+1, at, a.UserID, a.Agent, via(a), id, appID); err != nil {
			return err
		}
		if err := remember(ctx, tx, appID, id, revision+1, opRestore, data, at, a, Change{}); err != nil {
			return err
		}
		if err := s.syncRecordReminders(ctx, tx, appID, id); err != nil {
			return err
		}
		restored, _, err = scanRecord(tx.QueryRowContext(ctx, recordSelect+` WHERE r.id = ? AND r.app_id = ?`, id, appID), def)
		return err
	})
	return restored, err
}
