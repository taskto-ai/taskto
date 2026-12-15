package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/recordaccess"
)

const (
	NoLinkFilter  Reason = "no_link_filter"
	BadLinkFields Reason = "bad_link_fields"
)

var ErrLinkGone = errors.New("the link's filter no longer fits its collection")

type LinkSpec struct {
	Filters []Filter `json:"filters"`
	Fields  []string `json:"fields"`
	Desc    bool     `json:"desc"`
}

type LinkPage struct {
	Fields []string
	Rows   []map[string]any
	Next   string
}

func (s *Service) linkView(ctx context.Context, tx *sql.Tx, maker int64, at Place, find string, arg any) (view, error) {
	if _, err := s.authorize(ctx, tx, maker, at, toRead); err != nil {
		return view{}, err
	}
	c, st, err := scan(tx.QueryRowContext(ctx, columns+` AND `+find, at.Space.ID, at.Space.Generation, at.AppID, arg))
	if err != nil {
		return view{}, err
	}
	d, err := s.records.CheckTx(ctx, tx, maker, c.Access(), recordaccess.List)
	if err != nil {
		return view{}, err
	}
	return view{col: c, st: st, d: d}, nil
}

func (v view) linkFilters(spec LinkSpec) (where, error) {
	var w where
	v.readable(&w, false)
	for _, f := range spec.Filters {
		if err := v.filter(&w, f); err != nil {
			return where{}, err
		}
	}
	return w, nil
}

func (s *Service) CheckLinkTx(ctx context.Context, tx *sql.Tx, maker int64, at Place, name string, spec LinkSpec) (Collection, error) {
	if len(spec.Filters) == 0 || len(spec.Filters) > maxFilters {
		return Collection{}, refuse("", NoLinkFilter)
	}
	if len(spec.Fields) == 0 || len(spec.Fields) > MaxFields {
		return Collection{}, refuse("", BadLinkFields)
	}
	v, err := s.linkView(ctx, tx, maker, at, `c.name = ?`, name)
	if err != nil {
		return Collection{}, err
	}
	seen := map[string]bool{}
	for _, field := range spec.Fields {
		if seen[field] {
			return Collection{}, refuse(field, BadLinkFields)
		}
		seen[field] = true
		if _, err := v.field(field); err != nil {
			return Collection{}, err
		}
	}
	if _, err := v.linkFilters(spec); err != nil {
		return Collection{}, err
	}
	return v.col, nil
}

func (s *Service) LinkPageTx(ctx context.Context, tx *sql.Tx, maker int64, at Place, collection int64, spec LinkSpec, cursorText string, size int) (LinkPage, error) {
	v, err := s.linkView(ctx, tx, maker, at, `c.id = ?`, collection)
	if err != nil {
		return LinkPage{}, err
	}
	w, err := v.linkFilters(spec)
	var refused *Error
	if errors.As(err, &refused) {
		return LinkPage{}, ErrLinkGone
	}
	if err != nil {
		return LinkPage{}, err
	}
	q := Query{Desc: spec.Desc, Limit: size, Cursor: cursorText}
	after, err := readCursor(q)
	if err != nil {
		return LinkPage{}, err
	}
	records, next, err := v.page(ctx, tx, w, sortKey{expr: columnSorts[""]}, after, q)
	if err != nil {
		return LinkPage{}, err
	}
	page := LinkPage{Fields: []string{}, Rows: make([]map[string]any, 0, len(records)), Next: next}
	for _, field := range spec.Fields {
		if _, err := v.field(field); err == nil {
			page.Fields = append(page.Fields, field)
		}
	}
	for _, r := range records {
		row := map[string]any{}
		for _, field := range page.Fields {
			if value, ok := r.Data[field]; ok {
				row[field] = value
			}
		}
		page.Rows = append(page.Rows, row)
	}
	return page, nil
}
