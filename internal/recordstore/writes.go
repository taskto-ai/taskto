package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"slices"

	"taskto.ai/taskto/internal/recordaccess"
)

var ErrConflict = errors.New("the record changed since that version")

type ConflictError struct{ Current Record }

func (e *ConflictError) Error() string { return ErrConflict.Error() }

func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

func (v view) current(ctx context.Context, tx *sql.Tx, id, version int64) (Record, error) {
	r, err := v.row(ctx, tx, id)
	if err != nil {
		return Record{}, err
	}
	if r.Version != version {
		return Record{}, &ConflictError{Current: v.shown(r)}
	}
	return r, nil
}

func (rs Records) Update(ctx context.Context, by Actor, at Place, name string, id, version int64, fields map[string]any) (Record, error) {
	if err := by.check(); err != nil {
		return Record{}, err
	}
	s := rs.s
	limit := s.Limits().RecordBytes
	var out Record
	err := s.withRecords(ctx, by.ID, at, name, recordaccess.Update, func(tx *sql.Tx, v view) error {
		if err := v.st.unmanaged(fields); err != nil {
			return err
		}
		r, err := v.current(ctx, tx, id, version)
		if err != nil {
			return err
		}
		data, err := v.st.merged(r.Data, fields)
		if err != nil {
			return err
		}
		if err := s.refsReadable(ctx, tx, v, data, slices.Sorted(maps.Keys(fields))); err != nil {
			return err
		}
		out, err = s.write(ctx, tx, v, r, data, limit, by.who())
		return err
	})
	return out, err
}

func (rs Records) Delete(ctx context.Context, by Actor, at Place, name string, id, version int64) error {
	if err := by.check(); err != nil {
		return err
	}
	return rs.s.withRecords(ctx, by.ID, at, name, recordaccess.Delete, func(tx *sql.Tx, v view) error {
		r, err := v.current(ctx, tx, id, version)
		if err != nil {
			return err
		}
		var raw string
		if err := tx.QueryRowContext(ctx, `UPDATE records SET deleted_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'),
			deleted_by = ?, deleted_via = ?, deleted_token = ?, deleted_action = ?, version = version + 1
			WHERE id = ? RETURNING data`, by.ID, by.Via, nullText(by.Token), nullText(by.Action), r.ID).Scan(&raw); err != nil {
			return err
		}
		r.Version++
		return recordHistory(ctx, tx, v.col.ID, r, "delete", raw, by.who())
	})
}

func (rs Records) Restore(ctx context.Context, by Actor, at Place, name string, id, version int64) (Record, error) {
	if err := by.check(); err != nil {
		return Record{}, err
	}
	s := rs.s
	var out Record
	err := s.withRecords(ctx, by.ID, at, name, recordaccess.Update, func(tx *sql.Tx, v view) error {
		r, err := v.kept(ctx, tx, id)
		if err != nil {
			return err
		}
		if r.DeletedAt == nil || r.Version != version {
			return &ConflictError{Current: v.shown(r)}
		}
		if err := v.st.valid(r.Data); err != nil {
			return err
		}
		v.refsKept = true
		if err := s.refsReadable(ctx, tx, v, r.Data, nil); err != nil {
			return err
		}
		raw, err := encode(r.Data, math.MaxInt)
		if err != nil {
			return err
		}
		if err := v.reserve(len(raw)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE records SET deleted_at = NULL, deleted_by = NULL, version = version + 1,
			deleted_via = NULL, deleted_token = NULL, deleted_action = NULL,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, r.ID); err != nil {
			return err
		}
		if err := by.who().updated(ctx, tx, r.ID); err != nil {
			return err
		}
		if r, err = v.row(ctx, tx, r.ID); err != nil {
			return err
		}
		if err := recordHistory(ctx, tx, v.col.ID, r, "restore", raw, by.who()); err != nil {
			return err
		}
		out = v.shown(r)
		return nil
	})
	return out, err
}

func (s *Service) write(ctx context.Context, tx *sql.Tx, v view, r Record, data map[string]any, limit int, by who) (Record, error) {
	raw, err := encode(data, limit)
	if err != nil {
		return Record{}, err
	}
	if was, err := encode(r.Data, math.MaxInt); err == nil && was == raw {
		return v.shown(r), nil
	}
	if err := v.reserve(2 * len(raw)); err != nil {
		return Record{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE records SET data = ?, declared = ?, version = version + 1,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, raw, v.col.Version, r.ID); err != nil {
		return Record{}, err
	}
	if err := by.updated(ctx, tx, r.ID); err != nil {
		return Record{}, err
	}
	if r, err = v.kept(ctx, tx, r.ID); err != nil {
		return Record{}, err
	}
	return v.shown(r), recordHistory(ctx, tx, v.col.ID, r, "update", raw, by)
}

func (d Declaration) valid(data map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(data)) {
		if f, ok := d.Fields[name]; ok && f.CheckValue(data[name]) != nil {
			return refuse(name, BadValue)
		}
	}
	return d.complete(data)
}

func (d Declaration) merged(old, fields map[string]any) (map[string]any, error) {
	fields, err := normalize(fields)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(old)
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f, ok := d.Fields[name]
		switch {
		case !ok:
			return nil, refuse(name, UnknownField)
		case fields[name] == nil:
			delete(out, name)
		case f.CheckValue(fields[name]) != nil:
			return nil, refuse(name, BadValue)
		default:
			out[name] = f.canonical(fields[name])
		}
	}
	return out, d.complete(out)
}

type Entry struct {
	Op          string         `json:"op"`
	Data        map[string]any `json:"data" apitypes:"json"`
	Version     int64          `json:"version"`
	Actor       *int64         `json:"actor"`
	Via         Via            `json:"via"`
	At          string         `json:"at"`
	Token       string         `json:"token,omitempty"`
	Action      string         `json:"action,omitempty"`
	System      string         `json:"system,omitempty"`
	Effect      int64          `json:"effect,omitempty"`
	Publication int64          `json:"publication,omitempty"`
	Synthetic   bool           `json:"synthetic,omitempty"`
}

func (rs Records) History(ctx context.Context, actor int64, at Place, name string, id int64) ([]Entry, error) {
	s := rs.s
	var out []Entry
	err := s.withRecords(ctx, actor, at, name, recordaccess.Get, func(tx *sql.Tx, v view) error {
		if _, err := v.kept(ctx, tx, id); errors.Is(err, ErrRecordNotFound) {
			if err := s.deletedHistory(ctx, tx, v, id); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		var err error
		out, err = v.entries(ctx, tx, id)
		return err
	})
	return out, err
}

func (s *Service) deletedHistory(ctx context.Context, tx *sql.Tx, v view, id int64) error {
	var deleted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM record_history WHERE record_id = ? AND collection_id = ?)
		AND NOT EXISTS (SELECT 1 FROM records WHERE id = ? AND deleted_at IS NULL)`, id, v.col.ID, id).Scan(&deleted); err != nil {
		return err
	}
	if !deleted {
		return ErrRecordNotFound
	}
	space, data, err := s.manages(ctx, tx, v)
	if err != nil {
		return err
	}
	if !space && !data {
		return ErrRecordNotFound
	}
	return nil
}

func (s *Service) manages(ctx context.Context, tx *sql.Tx, v view) (space, data bool, err error) {
	chk := s.spaces.On(tx)
	if space, err = chk.ManagesSpace(ctx, v.d.UserID, v.d.Space); err != nil || v.col.AppID == 0 {
		return space, false, err
	}
	app, err := chk.App(ctx, v.d.UserID, v.col.SpaceID, v.col.AppID)
	return space, app.ManagesData(), err
}

func (v view) entries(ctx context.Context, tx *sql.Tx, id int64) ([]Entry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT op, data, version, actor, via, at,
		ifnull(token, ''), ifnull(action, ''), ifnull(system, ''), ifnull(effect, 0), ifnull(publication, 0), synthetic FROM record_history
		WHERE record_id = ? AND collection_id = ? ORDER BY id`, id, v.col.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var raw string
		var by sql.NullInt64
		if err := rows.Scan(&e.Op, &raw, &e.Version, &by, &e.Via, &e.At,
			&e.Token, &e.Action, &e.System, &e.Effect, &e.Publication, &e.Synthetic); err != nil {
			return nil, err
		}
		if by.Valid {
			e.Actor = &by.Int64
		}
		data, err := decodeData(raw)
		if err != nil {
			return nil, err
		}
		e.Data = v.shown(Record{Data: data}).Data
		out = append(out, e)
	}
	return out, rows.Err()
}
