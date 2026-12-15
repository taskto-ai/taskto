package recordstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

type Filter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value" apitypes:"json"`
}

type Query struct {
	Filters []Filter `json:"filters"`
	Sort    string   `json:"sort"`
	Desc    bool     `json:"desc"`
	Limit   int      `json:"limit"`
	Cursor  string   `json:"cursor"`
	Deleted bool     `json:"deleted"`
}

type Page struct {
	Records []Record     `json:"records"`
	Count   int64        `json:"count"`
	Scope   access.Scope `json:"scope"`
	Next    string       `json:"next,omitempty"`
}

const maxFilters, maxIn = 20, 100

var comparisons = map[string]string{"=": " = ?", "!=": " != ?", "<": " < ?", "<=": " <= ?", ">": " > ?", ">=": " >= ?"}

var columnSorts = map[string]string{"": "r.id", "id": "r.id", "created_at": "r.created_at", "updated_at": "r.updated_at"}

type where struct {
	sql  []string
	args []any
}

func (w *where) add(cond string, args ...any) {
	w.sql = append(w.sql, cond)
	w.args = append(w.args, args...)
}

func (w where) String() string { return strings.Join(w.sql, " AND ") }

func (v view) readable(w *where, deleted bool) {
	w.add("r.collection_id = ?", v.col.ID)
	if deleted {
		w.add("r.deleted_at IS NOT NULL")
	} else {
		w.add("r.deleted_at IS NULL")
	}
	switch {
	case v.d.Scope == access.ScopeAll:
	case v.orphans:
		w.add("(r.created_by = ? OR r.created_by IS NULL)", v.d.UserID)
	default:
		w.add("r.created_by = ?", v.d.UserID)
	}
}

func (v view) field(name string) (Field, error) {
	f, ok := v.st.Fields[name]
	if !ok {
		return Field{}, refuse(name, UnknownField)
	}
	if f.WriteOnly && !v.full {
		return Field{}, refuse(name, WriteOnlyField)
	}
	return f, nil
}

func (v view) filter(w *where, f Filter) error {
	spec, err := v.field(f.Field)
	if err != nil {
		return err
	}
	if spec.managed() {
		return refuse(f.Field, BadFilter)
	}
	path := "$." + f.Field
	if f.Op == "exists" {
		want, ok := f.Value.(bool)
		if !ok {
			return refuse(f.Field, BadFilter)
		}
		cond := "json_type(r.data, ?) IS NULL"
		if want {
			cond = "json_type(r.data, ?) IS NOT NULL"
		}
		w.add(cond, path)
		return nil
	}
	if spec.Type == List {
		return refuse(f.Field, BadFilter)
	}
	if f.Op == "in" {
		normal, err := normalize(f.Value)
		values, ok := normal.([]any)
		if err != nil {
			ok = false
		}
		if !ok || len(values) == 0 || len(values) > maxIn {
			return refuse(f.Field, BadFilter)
		}
		args := []any{path}
		for _, value := range values {
			b, err := bound(spec, f.Field, value)
			if err != nil {
				return err
			}
			args = append(args, b)
		}
		w.add("json_extract(r.data, ?) IN (?"+strings.Repeat(", ?", len(values)-1)+")", args...)
		return nil
	}
	cmp, ok := comparisons[f.Op]
	if !ok {
		return refuse(f.Field, BadFilter)
	}
	b, err := bound(spec, f.Field, f.Value)
	if err != nil {
		return err
	}
	w.add("json_extract(r.data, ?)"+cmp, path, b)
	return nil
}

func bound(spec Field, name string, value any) (any, error) {
	value, err := normalize(value)
	if err != nil || (Field{Type: spec.Type, Items: spec.Items}).CheckValue(value) != nil {
		return nil, refuse(name, BadFilter)
	}
	switch x := spec.canonical(value).(type) {
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case json.Number:
		return number(x), nil
	default:
		return x, nil
	}
}

func number(n json.Number) any {
	if i, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		return i
	}
	f, _ := n.Float64()
	return f
}

type sortKey struct {
	expr string
	args []any
}

func (v view) sortKey(q Query) (sortKey, error) {
	if col, ok := columnSorts[q.Sort]; ok {
		return sortKey{expr: col}, nil
	}
	spec, err := v.field(q.Sort)
	if err != nil {
		return sortKey{}, err
	}
	if spec.Type == List || spec.managed() {
		return sortKey{}, refuse(q.Sort, BadSort)
	}
	return sortKey{expr: "json_extract(r.data, ?)", args: []any{"$." + q.Sort}}, nil
}

type cursor struct {
	Sort    string `json:"s"`
	Desc    bool   `json:"d"`
	Deleted bool   `json:"x,omitempty"`
	Missing bool   `json:"n"`
	Real    bool   `json:"r"`
	Key     any    `json:"k"`
	ID      int64  `json:"i"`
}

func (c cursor) encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func readCursor(q Query) (*cursor, error) {
	if q.Cursor == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	var c cursor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err != nil || dec.Decode(&c) != nil || c.Sort != q.Sort || c.Desc != q.Desc || c.Deleted != q.Deleted {
		return nil, refuse("", BadCursor)
	}
	switch k := c.Key.(type) {
	case json.Number:
		c.Key = number(k)
		if c.Real {
			f, err := k.Float64()
			if err != nil {
				return nil, refuse("", BadCursor)
			}
			c.Key = f
		}
	case string:
	case nil:
		if !c.Missing {
			return nil, refuse("", BadCursor)
		}
	default:
		return nil, refuse("", BadCursor)
	}
	return &c, nil
}

func (c *cursor) after(w *where) {
	if c == nil {
		return
	}
	cmp := ">"
	if c.Desc {
		cmp = "<"
	}
	if c.Missing {
		w.add("k IS NULL AND id "+cmp+" ?", c.ID)
		return
	}
	w.add("(k IS NULL OR k "+cmp+" ? OR (k = ? AND id "+cmp+" ?))", c.Key, c.Key, c.ID)
}

func (rs Records) List(ctx context.Context, actor int64, at Place, name string, q Query) (Page, error) {
	s := rs.s
	pageSize := s.Limits().PageSize
	if q.Limit <= 0 || q.Limit > pageSize {
		q.Limit = pageSize
	}
	if len(q.Filters) > maxFilters {
		return Page{}, refuse("", BadFilter)
	}
	after, err := readCursor(q)
	if err != nil {
		return Page{}, err
	}
	var page Page
	err = s.withRecords(ctx, actor, at, name, recordaccess.List, func(tx *sql.Tx, v view) error {
		var w where
		v.readable(&w, q.Deleted)
		for _, f := range q.Filters {
			if err := v.filter(&w, f); err != nil {
				return err
			}
		}
		key, err := v.sortKey(q)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM records r WHERE `+w.String(), w.args...).Scan(&page.Count); err != nil {
			return err
		}
		page.Records, page.Next, err = v.page(ctx, tx, w, key, after, q)
		page.Scope = v.d.Scope
		return err
	})
	return page, err
}

func (v view) page(ctx context.Context, tx *sql.Tx, w where, key sortKey, after *cursor, q Query) ([]Record, string, error) {
	var outer where
	outer.add("1 = 1")
	after.after(&outer)
	dir := "ASC"
	if q.Desc {
		dir = "DESC"
	}
	args := append(append(append([]any{}, key.args...), w.args...), outer.args...)
	stmt := strings.Join([]string{
		"WITH seen AS (SELECT", recordColumns, ",", key.expr, "AS k FROM records r WHERE", w.String(), ")",
		"SELECT r.* FROM seen r WHERE", outer.String(),
		"ORDER BY k IS NULL, k", dir, ", id", dir, "LIMIT ?",
	}, " ")
	rows, err := tx.QueryContext(ctx, stmt, append(args, q.Limit+1)...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []Record{}
	var last cursor
	for rows.Next() {
		var k any
		r, err := scanRecord(rows, &k)
		if err != nil {
			return nil, "", err
		}
		if len(out) == q.Limit {
			return out, last.encode(), rows.Err()
		}
		out = append(out, v.shown(r))
		_, real := k.(float64)
		last = cursor{Sort: q.Sort, Desc: q.Desc, Deleted: q.Deleted, Missing: k == nil, Real: real, Key: k, ID: r.ID}
	}
	return out, "", rows.Err()
}
