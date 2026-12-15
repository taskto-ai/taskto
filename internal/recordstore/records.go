package recordstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordaccess"
)

type Via string

const (
	ViaApp     Via = "app"
	ViaAgent   Via = "agent"
	ViaCLI     Via = "cli"
	ViaRoutine Via = "routine"
	ViaAPI     Via = "api"
)

type Actor struct {
	ID     int64
	Via    Via
	Token  string
	Action string
}

type Record struct {
	ID        int64          `json:"id"`
	Data      map[string]any `json:"data" apitypes:"json"`
	CreatedBy *int64         `json:"created_by"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	Version   int64          `json:"version"`
	DeletedAt *string        `json:"deleted_at,omitempty"`
	DeletedBy *int64         `json:"deleted_by,omitempty"`
	UpdatedBy *int64         `json:"updated_by"`
	Created   Attribution    `json:"created"`
	Updated   Attribution    `json:"updated"`
	Deleted   *Attribution   `json:"deleted,omitempty"`
}

type Limits struct {
	RecordBytes int
	PageSize    int
}

var DefaultLimits = Limits{RecordBytes: 64 << 10, PageSize: 100}

const maxClientKey = 128

const (
	UnknownField   Reason = "unknown_field"
	BadValue       Reason = "bad_value"
	MissingField   Reason = "missing_field"
	BadFilter      Reason = "bad_filter"
	BadSort        Reason = "bad_sort"
	BadCursor      Reason = "bad_cursor"
	BadClientKey   Reason = "bad_client_key"
	KeyDeleted     Reason = "key_deleted"
	NoChange       Reason = "no_change"
	BadPublication Reason = "bad_publication"
	BadVia         Reason = "bad_via"
	BadActor       Reason = "bad_actor"
	RecordTooLarge Reason = "record_too_large"
	WriteOnlyField Reason = "write_only"
	BadRef         Reason = "bad_ref"
)

var ErrRecordNotFound = errors.New("record not found")

type Records struct{ s *Service }

func (s *Service) Records() Records { return Records{s: s} }

func (s *Service) Limits() Limits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits
}

func (s *Service) SetLimits(l Limits) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.RecordBytes <= 0 {
		l.RecordBytes = DefaultLimits.RecordBytes
	}
	if l.PageSize <= 0 {
		l.PageSize = DefaultLimits.PageSize
	}
	s.limits = l
}

type view struct {
	col      Collection
	st       stored
	d        recordaccess.Decision
	full     bool
	orphans  bool
	system   bool
	refsKept bool
	reserve  func(n int) error
}

func (s *Service) withRecords(ctx context.Context, actor int64, at Place, name string, op recordaccess.Op,
	fn func(tx *sql.Tx, v view) error) error {
	reads := op == recordaccess.List || op == recordaccess.Get
	if !reads && s.beforeWrite != nil {
		s.beforeWrite()
	}
	var held holds
	defer held.release()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: reads})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := s.authorize(ctx, tx, actor, at, toRead); err != nil {
		return err
	}
	c, st, err := load(ctx, tx, at, name)
	if err != nil {
		return err
	}
	v, err := s.open(ctx, tx, actor, c, st, op, &held)
	if err != nil {
		return err
	}
	if err := fn(tx, v); err != nil {
		return err
	}
	return s.quota.Commit(tx, held)
}

type holds []*quota.Reservation

func (h *holds) release() {
	for _, r := range *h {
		r.Release()
	}
	*h = nil
}

func (s *Service) open(ctx context.Context, tx *sql.Tx, actor int64, c Collection, st stored, op recordaccess.Op, held *holds) (view, error) {
	d, err := s.records.CheckTx(ctx, tx, actor, c.Access(), op)
	if err != nil {
		return view{}, err
	}
	v := view{col: c, st: st, d: d, reserve: s.reserver(ctx, tx, d.Space, held)}
	if st.hidesFields() || d.Scope == access.ScopeOwn {
		space, data, err := s.manages(ctx, tx, v)
		if err != nil {
			return view{}, err
		}
		v.full, v.orphans = space || data, space
	}
	return v, nil
}

func (s *Service) reserver(ctx context.Context, tx *sql.Tx, sp access.Space, held *holds) func(int) error {
	return func(n int) error {
		if s.quota == nil {
			return nil
		}
		r, err := s.quota.Reserve(ctx, tx, sp, int64(n))
		*held = append(*held, r)
		return err
	}
}

func (v view) shown(r Record) Record {
	data := make(map[string]any, len(r.Data))
	for name, value := range r.Data {
		if f, declared := v.st.Fields[name]; declared && (v.full || !f.WriteOnly) {
			data[name] = value
		}
	}
	r.Data = data
	return r
}

const recordColumns = `r.id, r.data, r.created_by, r.created_at, r.updated_at, r.version, r.deleted_at, r.deleted_by` + attributionColumns

func scanRecord(row interface{ Scan(...any) error }, extra ...any) (Record, error) {
	var r Record
	var raw string
	var by, deletedBy sql.NullInt64
	var deletedAt sql.NullString
	var attr scannedAttribution
	dest := append([]any{&r.ID, &raw, &by, &r.CreatedAt, &r.UpdatedAt, &r.Version, &deletedAt, &deletedBy}, attr.targets()...)
	err := row.Scan(append(dest, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrRecordNotFound
	}
	if err != nil {
		return Record{}, err
	}
	if by.Valid {
		r.CreatedBy = &by.Int64
	}
	if deletedAt.Valid {
		r.DeletedAt = &deletedAt.String
	}
	if deletedBy.Valid {
		r.DeletedBy = &deletedBy.Int64
	}
	attr.fill(&r)
	r.Data, err = decodeData(raw)
	return r, err
}

func decodeData(raw string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil {
		return nil, err
	}
	return data, nil
}

func (r Record) creator() sql.NullInt64 {
	if r.CreatedBy == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *r.CreatedBy, Valid: true}
}

func (v view) row(ctx context.Context, tx *sql.Tx, id int64) (Record, error) {
	r, err := v.kept(ctx, tx, id)
	if err == nil && r.DeletedAt != nil {
		return Record{}, ErrRecordNotFound
	}
	return r, err
}

func (v view) kept(ctx context.Context, tx *sql.Tx, id int64) (Record, error) {
	r, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM records r
		WHERE r.id = ? AND r.collection_id = ?`, id, v.col.ID))
	if err != nil {
		return Record{}, err
	}
	if !v.d.Sees(r.creator()) && (r.CreatedBy != nil || !v.orphans) {
		return Record{}, ErrRecordNotFound
	}
	return r, nil
}

func (rs Records) Get(ctx context.Context, actor int64, at Place, name string, id int64) (Record, error) {
	s := rs.s
	var out Record
	err := s.withRecords(ctx, actor, at, name, recordaccess.Get, func(tx *sql.Tx, v view) error {
		r, err := v.row(ctx, tx, id)
		out = v.shown(r)
		return err
	})
	return out, err
}

func (rs Records) Create(ctx context.Context, by Actor, at Place, name string, fields map[string]any, clientKey string) (Record, error) {
	if err := by.check(); err != nil {
		return Record{}, err
	}
	if len(clientKey) > maxClientKey {
		return Record{}, refuse("", BadClientKey)
	}
	s := rs.s
	key := sql.NullString{String: clientKey, Valid: clientKey != ""}
	limit := s.Limits().RecordBytes
	var out Record
	err := s.withRecords(ctx, by.ID, at, name, recordaccess.Create, func(tx *sql.Tx, v view) error {
		if err := v.st.unmanaged(fields); err != nil {
			return err
		}
		if key.Valid {
			r, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM records r
				WHERE r.collection_id = ? AND r.created_by = ? AND r.client_key = ?`, v.col.ID, by.ID, key))
			if err == nil && r.DeletedAt != nil {
				return refuse("", KeyDeleted)
			}
			if err == nil {
				out = v.shown(r)
				return nil
			}
			if !errors.Is(err, ErrRecordNotFound) {
				return err
			}
		}
		r, err := s.insert(ctx, tx, v, by.who(), fields, key, limit)
		out = v.shown(r)
		return err
	})
	return out, err
}

func (s *Service) insert(ctx context.Context, tx *sql.Tx, v view, by who, fields map[string]any, key sql.NullString, limit int) (Record, error) {
	data, err := v.st.created(fields)
	if err != nil {
		return Record{}, err
	}
	if err := s.refsReadable(ctx, tx, v, data, nil); err != nil {
		return Record{}, err
	}
	raw, err := encode(data, limit)
	if err != nil {
		return Record{}, err
	}
	if err := v.reserve(2 * len(raw)); err != nil {
		return Record{}, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO records (collection_id, data, declared, created_by, client_key,
		created_via, created_token, created_action, created_system, created_publication,
		updated_by, updated_via, updated_token, updated_action, updated_system)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, v.col.ID, raw, v.col.Version, by.user, key,
		by.via, by.token, by.action, by.system, by.publication,
		by.user, by.via, by.token, by.action, by.system).Scan(&id); err != nil {
		return Record{}, err
	}
	r, err := v.row(ctx, tx, id)
	if err != nil {
		return Record{}, err
	}
	return r, recordHistory(ctx, tx, v.col.ID, r, "create", raw, by)
}

func encode(data map[string]any, limit int) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", refuse("", BadValue)
	}
	if len(raw) > limit {
		return "", refuse("", RecordTooLarge)
	}
	return string(raw), nil
}

func normalize[T any](v T) (T, error) {
	var out T
	raw, err := json.Marshal(v)
	if err != nil {
		return out, refuse("", BadValue)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return out, refuse("", BadValue)
	}
	return out, nil
}

func (d Declaration) created(fields map[string]any) (map[string]any, error) {
	fields, err := normalize(fields)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f, ok := d.Fields[name]
		if !ok {
			return nil, refuse(name, UnknownField)
		}
		if fields[name] == nil {
			continue
		}
		if f.CheckValue(fields[name]) != nil {
			return nil, refuse(name, BadValue)
		}
		out[name] = f.canonical(fields[name])
	}
	for _, name := range sortedNames(d.Fields) {
		f := d.Fields[name]
		if _, set := out[name]; set || f.Default == nil {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(f.Default))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		out[name] = f.canonical(value)
	}
	return out, d.complete(out)
}

func (d Declaration) complete(data map[string]any) error {
	for _, name := range sortedNames(d.Fields) {
		if _, set := data[name]; d.Fields[name].Required && !set {
			return refuse(name, MissingField)
		}
	}
	return nil
}

func (d Declaration) hidesFields() bool {
	for _, f := range d.Fields {
		if f.WriteOnly {
			return true
		}
	}
	return false
}
