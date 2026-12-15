package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

const MaxImportRecords = 10000

const TooManyRecords Reason = "too_many_records"

type Exported struct {
	Name        string      `json:"name"`
	AppID       int64       `json:"app_id,omitempty"`
	Declaration Declaration `json:"declaration"`
	Records     []Record    `json:"records"`
}

func (s *Service) Export(ctx context.Context, actor int64, sp access.Space) ([]Exported, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := s.spaces.On(tx).Check(ctx, actor, sp.ID)
	if err != nil {
		return nil, err
	}
	if cur.WorkspaceID != sp.WorkspaceID || cur.Generation != sp.Generation {
		return nil, access.ErrNotFound
	}
	cols, err := collectionsIn(ctx, tx, sp)
	if err != nil {
		return nil, err
	}
	out := []Exported{}
	var held holds
	defer held.release()
	for _, c := range cols {
		v, err := s.open(ctx, tx, actor, c.col, c.st, recordaccess.List, &held)
		if errors.Is(err, recordaccess.ErrForbidden) || errors.Is(err, access.ErrAppNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		records, err := v.all(ctx, tx)
		if err != nil {
			return nil, err
		}
		out = append(out, Exported{Name: c.col.Name, AppID: c.col.AppID, Declaration: c.col.Declaration, Records: records})
	}
	return out, tx.Commit()
}

type loaded struct {
	col Collection
	st  stored
}

func collectionsIn(ctx context.Context, tx *sql.Tx, sp access.Space) ([]loaded, error) {
	rows, err := tx.QueryContext(ctx, inSpace+` ORDER BY ifnull(c.app_id, 0), c.name`, sp.ID, sp.Generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []loaded
	for rows.Next() {
		c, st, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, loaded{c, st})
	}
	return out, rows.Err()
}

func (v view) all(ctx context.Context, tx *sql.Tx) ([]Record, error) {
	var w where
	v.readable(&w, false)
	stmt := strings.Join([]string{"SELECT", recordColumns, "FROM records r WHERE", w.String(), "ORDER BY r.id"}, " ")
	rows, err := tx.QueryContext(ctx, stmt, w.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v.shown(r))
	}
	return out, rows.Err()
}

func (s *Service) Import(ctx context.Context, by Actor, at Place, cols []Exported) ([]Collection, error) {
	if err := by.check(); err != nil {
		return nil, err
	}
	total := 0
	for _, c := range cols {
		if total += len(c.Records); total > MaxImportRecords {
			return nil, refuse("", TooManyRecords)
		}
		if err := checkName(c.Name); err != nil {
			return nil, err
		}
		if err := c.Declaration.checkIn(at.AppID != 0); err != nil {
			return nil, err
		}
	}
	limit := s.Limits().RecordBytes
	var held holds
	defer held.release()
	out := []Collection{}
	err := s.holding(ctx, by.ID, at, toDeclare, &held, func(tx *sql.Tx, g granted) error {
		for _, ec := range cols {
			c, err := declare(ctx, tx, g, at, ec.Name, ec.Declaration, by.ID)
			if err != nil {
				return err
			}
			v, err := s.open(ctx, tx, by.ID, c, stored{Declaration: c.Declaration}, recordaccess.Create, &held)
			if err != nil {
				return err
			}
			for _, r := range ec.Records {
				if err := v.st.unmanaged(r.Data); err != nil {
					return err
				}
				if _, err := s.insert(ctx, tx, v, by.who(), r.Data, sql.NullString{}, limit); err != nil {
					return err
				}
			}
			out = append(out, c)
		}
		return nil
	})
	return out, err
}
