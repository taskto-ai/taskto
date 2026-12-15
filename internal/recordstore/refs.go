package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

const instant = "2006-01-02T15:04:05.000000000Z"

func (f Field) canonical(v any) any {
	switch {
	case f.Type == DateTime:
		if s, ok := v.(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return t.UTC().Format(instant)
			}
		}
	case f.Type == List && f.Items != nil && f.Items.Type == DateTime:
		if items, ok := v.([]any); ok {
			out := make([]any, len(items))
			for i, it := range items {
				out[i] = f.Items.canonical(it)
			}
			return out
		}
	}
	return v
}

func refIDs(f Field, v any) []int64 {
	var values []any
	switch {
	case f.Type == Ref:
		values = []any{v}
	case f.Type == List && f.Items != nil && f.Items.Type == Ref:
		values, _ = v.([]any)
	}
	var out []int64
	for _, value := range values {
		if n, ok := numberValue(value, true); ok {
			out = append(out, int64(n))
		}
	}
	return out
}

func (s *Service) refsReadable(ctx context.Context, tx *sql.Tx, v view, data map[string]any, names []string) error {
	if names == nil {
		names = sortedNames(v.st.Fields)
	}
	for _, name := range names {
		for _, id := range refIDs(v.st.Fields[name], data[name]) {
			err := s.reads(ctx, tx, v, id)
			if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrAppNotFound) ||
				errors.Is(err, recordaccess.ErrForbidden) || errors.Is(err, ErrRecordNotFound) {
				return refuse(name, BadRef)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) reads(ctx context.Context, tx *sql.Tx, v view, id int64) error {
	if v.system {
		return liveInSpace(ctx, tx, v.d.Space, id)
	}
	at := Place{Space: v.d.Space}
	var name string
	err := tx.QueryRowContext(ctx, `SELECT c.name, ifnull(c.app_id, 0) FROM records r
		JOIN record_collections c ON c.id = r.collection_id
		WHERE r.id = ? AND c.space_id = ? AND c.space_generation = ?`, id, v.d.Space.ID, v.d.Space.Generation).Scan(&name, &at.AppID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRecordNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.authorize(ctx, tx, v.d.UserID, at, toRead); err != nil {
		return err
	}
	c, st, err := load(ctx, tx, at, name)
	if err != nil {
		return err
	}
	d, err := s.records.CheckTx(ctx, tx, v.d.UserID, c.Access(), recordaccess.Get)
	if err != nil {
		return err
	}
	target := view{col: c, st: st, d: d}
	if d.Scope == access.ScopeOwn {
		if target.orphans, _, err = s.manages(ctx, tx, target); err != nil {
			return err
		}
	}
	if v.refsKept {
		_, err = target.kept(ctx, tx, id)
		return err
	}
	_, err = target.row(ctx, tx, id)
	return err
}
