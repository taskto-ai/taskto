package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordaccess"
	"taskto.ai/taskto/internal/retention"
)

var (
	ErrNotFound  = errors.New("record collection not found")
	ErrExists    = errors.New("a record collection with this name is already there")
	ErrChanged   = errors.New("the record collection changed since that version")
	ErrForbidden = errors.New("this change of the record collection is not allowed")
)

type Place struct {
	Space access.Space
	AppID int64
}

type Collection struct {
	ID          int64            `json:"id"`
	SpaceID     int64            `json:"space_id"`
	AppID       int64            `json:"app_id,omitempty"`
	Name        string           `json:"name"`
	Version     int64            `json:"version"`
	Declaration Declaration      `json:"declaration"`
	Removed     map[string]Field `json:"removed,omitempty"`
	CreatedAt   string           `json:"created_at"`
	UpdatedAt   string           `json:"updated_at"`

	workspaceID, generation int64
}

func (c Collection) Access() recordaccess.Collection {
	return recordaccess.Collection{
		WorkspaceID: c.workspaceID, SpaceID: c.SpaceID, Generation: c.generation,
		AppID: c.AppID, Scope: c.Declaration.Scope,
	}
}

type Service struct {
	db      *sql.DB
	spaces  *access.Checker
	records *recordaccess.Checker

	mu     sync.Mutex
	limits Limits

	quota       *quota.Service
	beforeWrite func()
}

func (s *Service) WithQuota(q *quota.Service) *Service {
	s.quota = q
	return s
}

func New(db *sql.DB, spaces *access.Checker) *Service {
	return &Service{db: db, spaces: spaces, records: recordaccess.New(spaces), limits: DefaultLimits}
}

type need int

const (
	toRead need = iota
	toDeclare
	toErase
)

type granted struct {
	space access.Space
	reads bool
}

func (g granted) shown(c Collection) Collection {
	if !g.reads {
		c.Declaration, c.Removed = Declaration{}, nil
	}
	return c
}

func (s *Service) authorize(ctx context.Context, tx *sql.Tx, actor int64, at Place, n need) (granted, error) {
	chk := s.spaces.On(tx)
	sp, err := chk.Check(ctx, actor, at.Space.ID)
	if err != nil {
		return granted{}, err
	}
	if sp.WorkspaceID != at.Space.WorkspaceID || sp.Generation != at.Space.Generation {
		return granted{}, access.ErrNotFound
	}
	var app access.AppAccess
	if at.AppID != 0 {
		if app, err = chk.App(ctx, actor, sp.ID, at.AppID); err != nil {
			return granted{}, err
		}
	}
	manager := false
	if n == toErase {
		if manager, err = chk.ManagesSpace(ctx, actor, sp); err != nil {
			return granted{}, err
		}
	}
	if at.AppID != 0 && !app.View && !manager {
		return granted{}, access.ErrAppNotFound
	}
	allowed := true
	switch n {
	case toDeclare:
		allowed = sp.Access.Allows(access.Write) && (at.AppID == 0 || app.Design)
	case toErase:
		allowed = manager || (at.AppID != 0 && app.ManagesData())
	}
	if !allowed {
		return granted{}, ErrForbidden
	}
	return granted{space: sp, reads: at.AppID == 0 || app.View}, nil
}

func (s *Service) within(ctx context.Context, actor int64, at Place, n need, fn func(tx *sql.Tx, g granted) error) error {
	return s.holding(ctx, actor, at, n, &holds{}, fn)
}

func (s *Service) holding(ctx context.Context, actor int64, at Place, n need, held *holds, fn func(tx *sql.Tx, g granted) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: n == toRead})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.authorize(ctx, tx, actor, at, n)
	if err != nil {
		return err
	}
	if err := fn(tx, g); err != nil {
		return err
	}
	return s.quota.Commit(tx, *held)
}

const (
	inSpace = `SELECT c.id, s.workspace_id, c.space_id, c.space_generation, ifnull(c.app_id, 0), c.name,
	c.version, c.declaration, c.created_at, c.updated_at
	FROM record_collections c JOIN spaces s ON s.id = c.space_id
	WHERE c.space_id = ? AND c.space_generation = ? AND ` + notAppsOwn
	columns    = inSpace + ` AND ifnull(c.app_id, 0) = ?`
	notAppsOwn = `(c.app_id IS NULL OR c.name <> '` + AppCollection + `')`
)

func scan(row interface{ Scan(...any) error }, extra ...any) (Collection, stored, error) {
	var c Collection
	var raw string
	err := row.Scan(append([]any{&c.ID, &c.workspaceID, &c.SpaceID, &c.generation, &c.AppID, &c.Name,
		&c.Version, &raw, &c.CreatedAt, &c.UpdatedAt}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Collection{}, stored{}, ErrNotFound
	}
	if err != nil {
		return Collection{}, stored{}, err
	}
	var st stored
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return Collection{}, stored{}, err
	}
	c.Declaration, c.Removed = st.Declaration, st.Removed
	return c, st, nil
}

func load(ctx context.Context, tx *sql.Tx, at Place, name string) (Collection, stored, error) {
	return scan(tx.QueryRowContext(ctx, columns+` AND c.name = ?`, at.Space.ID, at.Space.Generation, at.AppID, name))
}

func (s *Service) Get(ctx context.Context, actor int64, at Place, name string) (Collection, error) {
	var c Collection
	err := s.within(ctx, actor, at, toRead, func(tx *sql.Tx, _ granted) (err error) {
		c, _, err = load(ctx, tx, at, name)
		return err
	})
	return c, err
}

func (s *Service) List(ctx context.Context, actor int64, at Place) ([]Collection, error) {
	out := []Collection{}
	err := s.within(ctx, actor, at, toRead, func(tx *sql.Tx, _ granted) error {
		rows, err := tx.QueryContext(ctx, columns+` ORDER BY c.name`, at.Space.ID, at.Space.Generation, at.AppID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, _, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Service) Declare(ctx context.Context, actor int64, at Place, name string, d Declaration) (Collection, error) {
	if err := checkName(name); err != nil {
		return Collection{}, err
	}
	if err := d.checkIn(at.AppID != 0); err != nil {
		return Collection{}, err
	}
	var c Collection
	err := s.within(ctx, actor, at, toDeclare, func(tx *sql.Tx, g granted) (err error) {
		c, err = declare(ctx, tx, g, at, name, d, actor)
		return err
	})
	return c, err
}

func declare(ctx context.Context, tx *sql.Tx, g granted, at Place, name string, d Declaration, actor int64) (Collection, error) {
	if at.AppID != 0 && name == AppCollection {
		return Collection{}, refuse(name, ReservedName)
	}
	if _, _, err := load(ctx, tx, at, name); !errors.Is(err, ErrNotFound) {
		if err == nil {
			err = ErrExists
		}
		return Collection{}, err
	}
	raw, err := json.Marshal(stored{Declaration: d})
	if err != nil {
		return Collection{}, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO record_collections
		(space_id, space_generation, app_id, name, version, declaration, created_by)
		VALUES (?, ?, ?, ?, 1, ?, ?) RETURNING id`,
		g.space.ID, g.space.Generation, sql.NullInt64{Int64: at.AppID, Valid: at.AppID != 0},
		name, string(raw), actor).Scan(&id); err != nil {
		return Collection{}, err
	}
	if err := history(ctx, tx, id, 1, "declare", "", raw, actor); err != nil {
		return Collection{}, err
	}
	c, _, err := load(ctx, tx, at, name)
	return c, err
}

func (s *Service) Change(ctx context.Context, actor int64, at Place, name string, version int64, d Declaration) (Collection, error) {
	return s.update(ctx, actor, at, toDeclare, name, version, "change", "", func(tx *sql.Tx, id int64, old stored) (stored, error) {
		var empty bool
		if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM records WHERE collection_id = ?)`, id).Scan(&empty); err != nil {
			return stored{}, err
		}
		if !empty {
			return old.change(d, at.AppID != 0)
		}
		return old.replaced(ctx, tx, id, d, at.AppID != 0)
	})
}

func (s *Service) Erase(ctx context.Context, actor int64, at Place, name string, version int64, field string) (Collection, error) {
	return s.update(ctx, actor, at, toErase, name, version, "erase", field, func(_ *sql.Tx, _ int64, old stored) (stored, error) {
		return old.erase(field)
	})
}

func (s *Service) update(ctx context.Context, actor int64, at Place, n need, name string, version int64,
	op, field string, next func(*sql.Tx, int64, stored) (stored, error)) (Collection, error) {
	var c Collection
	err := s.within(ctx, actor, at, n, func(tx *sql.Tx, g granted) error {
		sp := g.space
		cur, old, err := load(ctx, tx, at, name)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return ErrChanged
		}
		if op == "erase" {
			held, err := retention.SpaceIsHeld(ctx, tx, sp.ID, sp.Generation)
			if err != nil {
				return err
			}
			if held {
				return apierr.New(http.StatusConflict, apierr.CodeLegalHoldSpaceHeld, "this space is under a legal hold, so a field's values can't be erased until it is released")
			}
		}
		st, err := next(tx, cur.ID, old)
		if err != nil {
			return err
		}
		if reflect.DeepEqual(old, st) {
			c = g.shown(cur)
			return nil
		}
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE record_collections
			SET version = version + 1, declaration = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE id = ?`, string(raw), cur.ID); err != nil {
			return err
		}
		if err := history(ctx, tx, cur.ID, version+1, op, field, raw, actor); err != nil {
			return err
		}
		if op == "erase" {
			if err := eraseValues(ctx, tx, cur.ID, field); err != nil {
				return err
			}
		}
		if op == "erase" && sp.Kind == access.Shared {
			if err := audit.Record(ctx, tx, audit.Event{
				Workspace: sp.WorkspaceID, Actor: actor, Action: audit.RecordFieldErased,
				TargetType: audit.TargetSpace, Target: sp.ID,
				Details: audit.Details{"collection_id": cur.ID, "app": at.AppID != 0},
			}); err != nil {
				return err
			}
		}
		c, _, err = load(ctx, tx, at, name)
		c = g.shown(c)
		return err
	})
	return c, err
}

func history(ctx context.Context, tx *sql.Tx, id, version int64, op, field string, raw []byte, actor int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO record_collection_history
		(collection_id, version, op, field, declaration, actor) VALUES (?, ?, ?, ?, ?, ?)`,
		id, version, op, sql.NullString{String: field, Valid: field != ""}, string(raw), actor)
	return err
}

func eraseValues(ctx context.Context, tx *sql.Tx, collection int64, field string) error {
	path := "$." + field
	for _, stmt := range []string{
		`UPDATE records SET data = json_remove(data, ?) WHERE collection_id = ? AND json_type(data, ?) IS NOT NULL`,
		`UPDATE record_history SET data = json_remove(data, ?) WHERE collection_id = ? AND json_type(data, ?) IS NOT NULL`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, path, collection, path); err != nil {
			return err
		}
	}
	return nil
}
