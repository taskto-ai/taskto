package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

type SystemWriter struct {
	s    *Service
	tx   *sql.Tx
	held holds
}

func (s *Service) SystemWriter(tx *sql.Tx) *SystemWriter { return &SystemWriter{s: s, tx: tx} }

func (w *SystemWriter) Release() { w.held.release() }

func (w *SystemWriter) open(ctx context.Context, collection int64) (view, error) {
	var archived sql.NullString
	c, st, err := scan(w.tx.QueryRowContext(ctx, `SELECT c.id, s.workspace_id, c.space_id, c.space_generation, ifnull(c.app_id, 0), c.name,
		c.version, c.declaration, c.created_at, c.updated_at, s.archived_at
		FROM record_collections c JOIN spaces s ON s.id = c.space_id AND s.generation = c.space_generation
		WHERE c.id = ?`, collection), &archived)
	if err != nil {
		return view{}, err
	}
	if archived.Valid {
		return view{}, ErrForbidden
	}
	sp := access.Space{ID: c.SpaceID, WorkspaceID: c.workspaceID, Generation: c.generation}
	v := view{col: c, st: st, d: recordaccess.Decision{Space: sp, Scope: access.ScopeAll}, full: true, orphans: true, system: true}
	v.reserve = w.s.reserver(ctx, w.tx, sp, &w.held)
	return v, nil
}

func (w *SystemWriter) Create(ctx context.Context, collection int64, fields map[string]any, by System) (Record, error) {
	if err := by.check(true); err != nil {
		return Record{}, err
	}
	v, err := w.open(ctx, collection)
	if err != nil {
		return Record{}, err
	}
	return w.s.insert(ctx, w.tx, v, by.who(), fields, sql.NullString{}, w.s.Limits().RecordBytes)
}

func (w *SystemWriter) Update(ctx context.Context, collection, id, version int64, fields map[string]any, by System) (Record, error) {
	if err := by.check(false); err != nil {
		return Record{}, err
	}
	v, err := w.open(ctx, collection)
	if err != nil {
		return Record{}, err
	}
	r, err := v.current(ctx, w.tx, id, version)
	if err != nil {
		return Record{}, err
	}
	data, err := v.st.merged(r.Data, fields)
	if err != nil {
		return Record{}, err
	}
	if err := w.s.refsReadable(ctx, w.tx, v, data, slices.Sorted(maps.Keys(fields))); err != nil {
		return Record{}, err
	}
	return w.s.write(ctx, w.tx, v, r, data, w.s.Limits().RecordBytes, by.who())
}

func liveInSpace(ctx context.Context, tx *sql.Tx, sp access.Space, id int64) error {
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM records r JOIN record_collections c ON c.id = r.collection_id
		WHERE r.id = ? AND r.deleted_at IS NULL AND c.space_id = ? AND c.space_generation = ?`, id, sp.ID, sp.Generation).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRecordNotFound
	}
	return err
}
