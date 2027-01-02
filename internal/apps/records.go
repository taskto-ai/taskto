package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
	"taskto.ai/taskto/internal/recordstore"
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
	SELECT r.id, r.version, r.data, r.created_by,
		r.created_at, coalesce(cu.name, ''), r.created_via IS 'agent', r.created_token, coalesce(r.created_action, ''), r.created_system, r.created_publication, coalesce(cp.title, ''),
		r.updated_at, r.updated_by, coalesce(uu.name, ''), r.updated_via IS 'agent', r.updated_token, coalesce(r.updated_action, ''), r.updated_system, r.updated_effect,
		r.deleted_at, r.deleted_by, coalesce(du.name, ''), r.deleted_via IS 'agent', r.deleted_token, coalesce(r.deleted_action, '')`
	recordFrom = `
	FROM ` + recordstore.AppRecordsFrom + `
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

func (s *Service) recordReads(ctx context.Context, sp access.Space, a Actor, appID int64) (recordaccess.Decision, Definition, error) {
	if err := may(sp, access.Read); err != nil {
		return recordaccess.Decision{}, Definition{}, err
	}
	acc, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return recordaccess.Decision{}, Definition{}, err
	}
	if acc.ReadRecords == access.ScopeNone {
		return recordaccess.Decision{}, Definition{}, forbidden(capReadRecords)
	}
	ap, err := app(ctx, s.db, sp.ID, appID)
	if err != nil {
		return recordaccess.Decision{}, Definition{}, err
	}
	var def Definition
	if ap.liveDef != nil {
		def = *ap.liveDef
	}
	return readable(acc, a.UserID), def, nil
}

func (s *Service) recordHistory(ctx context.Context, sp access.Space, a Actor, appID, id int64) (History, error) {
	v, def, err := s.recordReads(ctx, sp, a, appID)
	if err != nil {
		return History{}, err
	}
	rec, creator, err := scanRecord(s.db.QueryRowContext(ctx, recordSelect+` WHERE r.id = ? AND c.app_id = ?`, id, appID), def)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !v.Sees(creator)) {
		return History{}, ErrNotFound
	}
	if err != nil {
		return History{}, err
	}
	const versions = `
		SELECT h.version, CASE h.op WHEN 'create' THEN 'insert' ELSE h.op END, h.data, h.at, h.actor, coalesce(u.name, ''), h.via IS 'agent', h.token, coalesce(h.action, ''), h.synthetic, h.system, h.effect, h.publication, coalesce(p.title, '')
		FROM ` + recordstore.AppHistoryFrom + ` LEFT JOIN users u ON u.id = h.actor LEFT JOIN publications p ON p.id = h.publication
		WHERE h.record_id = ? AND c.app_id = ?
		ORDER BY h.version DESC LIMIT ?`
	out := History{Record: rec, History: []Version{}}
	if rec.DeletedAt != nil {
		if out.Restorable, err = s.restorable(ctx, sp, a, appID, creator); err != nil {
			return History{}, err
		}
	}
	rows, err := s.db.QueryContext(ctx, versions, id, appID, MaxHistory+1)
	if err != nil {
		return History{}, err
	}
	defer rows.Close()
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
	v, def, err := s.recordReads(ctx, sp, a, appID)
	if err != nil {
		return Records{}, err
	}
	query, order := recordSelect+` WHERE c.app_id = ? AND r.deleted_at IS NULL`, ` ORDER BY r.updated_at DESC, r.id DESC LIMIT ?`
	if deleted {
		query, order = recordSelect+` WHERE c.app_id = ? AND r.deleted_at IS NOT NULL`, ` ORDER BY r.deleted_at DESC, r.id DESC LIMIT ?`
	}
	args := []any{appID}
	if v.Scope == access.ScopeOwn {
		query += ` AND r.created_by = ?`
		args = append(args, v.UserID)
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

func restoreScope(acc access.AppAccess, userID int64) (recordaccess.Decision, error) {
	if acc.ModifyRecords == access.ScopeNone {
		return recordaccess.Decision{}, forbidden(capModifyRecords)
	}
	return modifiable(acc, userID), nil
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

func (s *Service) restorable(ctx context.Context, sp access.Space, a Actor, appID int64, creator sql.NullInt64) (ok bool, err error) {
	err = s.read(ctx, func(tx *sql.Tx) error {
		ok, err = s.restorableBy(ctx, tx, sp, a, appID, creator)
		return err
	})
	return ok, err
}

func (s *Service) restorableBy(ctx context.Context, tx *sql.Tx, sp access.Space, a Actor, appID int64, creator sql.NullInt64) (bool, error) {
	var modify recordaccess.Decision
	acc, err := s.recheckApp(ctx, tx, a, sp.ID, appID)
	if err == nil {
		modify, err = restoreScope(acc, a.UserID)
	}
	if err == nil && !modify.Sees(creator) {
		err = ErrNotFound
	}
	if err == nil {
		_, err = restorePublished(ctx, tx, sp.ID, appID)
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
		acc, err := s.recheckApp(ctx, tx, a, sp.ID, appID)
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
		err = tx.QueryRowContext(ctx, `SELECT r.data, r.version, r.created_by, r.deleted_at FROM `+recordstore.AppRecordsFrom+` WHERE r.id = ? AND c.app_id = ?`, id, appID).
			Scan(&data, &revision, &creator, &deletedAt)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !modify.Sees(creator)) {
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
			if !deletedAt.Valid && readable(acc, a.UserID).Sees(creator) {
				e.current = item(def, Row{ID: id, Revision: revision, Data: fields})
			}
			return e
		}
		next, err := def.Collection.settle(fields)
		if err != nil {
			return err
		}
		if err := def.Collection.Fits(next); err != nil {
			return err
		}
		if !sameValue(fields, next) {
			if err := paymentMoneyLocked(ctx, tx, s.platform.Payments, appID, id, def, fields, next); err != nil {
				return err
			}
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			data = string(raw)
		}
		recs, err := s.records(ctx, tx, appID)
		if err != nil {
			return err
		}
		if err := recs.RestoreAs(ctx, id, revision+1, data, byPerson(now(), a, "")); err != nil {
			return err
		}
		if err := s.syncRecordReminders(ctx, tx, appID, id); err != nil {
			return err
		}
		restored, _, err = scanRecord(tx.QueryRowContext(ctx, recordSelect+` WHERE r.id = ? AND c.app_id = ?`, id, appID), def)
		return err
	})
	return restored, err
}
