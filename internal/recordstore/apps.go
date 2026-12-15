package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strconv"
)

const AppCollection = "records"

var ErrNoAppCollection = errors.New("the app has no record collection")

type AppWrite struct {
	At          string
	By          int64
	Agent       bool
	Token       string
	Action      string
	Integration int64
	Effect      int64
	Publication int64
}

func (w AppWrite) who() who {
	by := who{user: nullID(w.By), via: ViaApp, token: nullText(w.Token), action: nullText(w.Action),
		effect: nullID(w.Effect), publication: nullID(w.Publication), at: w.At}
	if w.Agent {
		by.via = ViaAgent
	}
	if w.Integration != 0 {
		by.system = nullText("integration:" + strconv.FormatInt(w.Integration, 10))
	}
	return by
}

type AppRecords struct {
	tx                  *sql.Tx
	collection, version int64
}

func OpenApp(ctx context.Context, tx *sql.Tx, app int64) (AppRecords, error) {
	a := AppRecords{tx: tx}
	err := tx.QueryRowContext(ctx, `SELECT id, version FROM record_collections WHERE app_id = ? AND name = ?`, app, AppCollection).
		Scan(&a.collection, &a.version)
	if errors.Is(err, sql.ErrNoRows) {
		return AppRecords{}, ErrNoAppCollection
	}
	return a, err
}

func (a AppRecords) Create(ctx context.Context, raw string, w AppWrite) (int64, error) {
	by := w.who()
	r := Record{Version: 1}
	if err := a.tx.QueryRowContext(ctx, `INSERT INTO records (collection_id, data, declared, created_by, created_at, updated_at,
		created_via, created_token, created_action, created_system, created_publication,
		updated_by, updated_via, updated_token, updated_action, updated_system)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, a.collection, raw, a.version, by.user, w.At, w.At,
		by.via, by.token, by.action, by.system, by.publication,
		by.user, by.via, by.token, by.action, by.system).Scan(&r.ID); err != nil {
		return 0, err
	}
	if by.user.Valid {
		r.CreatedBy = &by.user.Int64
	}
	return r.ID, recordHistory(ctx, a.tx, a.collection, r, "create", raw, by)
}

func (a AppRecords) Update(ctx context.Context, id, version int64, raw string, w AppWrite) error {
	by := w.who()
	return a.changed(ctx, id, version, "update", by, `UPDATE records SET data = ?, declared = ?, version = ?, updated_at = ?,
		updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?, updated_system = ?, updated_effect = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NULL RETURNING created_by, data`,
		raw, a.version, version, w.At, by.user, by.via, by.token, by.action, by.system, by.effect, id, a.collection, version-1)
}

func (a AppRecords) Delete(ctx context.Context, id, version int64, w AppWrite) error {
	by := w.who()
	return a.changed(ctx, id, version, "delete", by, `UPDATE records SET version = ?, deleted_at = ?, deleted_by = ?,
		deleted_via = ?, deleted_token = ?, deleted_action = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NULL RETURNING created_by, data`,
		version, w.At, by.user, by.via, by.token, by.action, id, a.collection, version-1)
}

func (a AppRecords) Restore(ctx context.Context, id, version int64, w AppWrite) error {
	by := w.who()
	return a.changed(ctx, id, version, "restore", by, `UPDATE records SET version = ?, deleted_at = NULL, deleted_by = NULL,
		deleted_via = NULL, deleted_token = NULL, deleted_action = NULL, updated_at = ?,
		updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?, updated_system = ?, updated_effect = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NOT NULL RETURNING created_by, data`,
		version, w.At, by.user, by.via, by.token, by.action, by.system, by.effect, id, a.collection, version-1)
}

func (a AppRecords) changed(ctx context.Context, id, version int64, op string, by who, query string, args ...any) error {
	var creator sql.NullInt64
	var raw string
	err := a.tx.QueryRowContext(ctx, query, args...).Scan(&creator, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRecordNotFound
	}
	if err != nil {
		return err
	}
	r := Record{ID: id, Version: version}
	if creator.Valid {
		r.CreatedBy = &creator.Int64
	}
	return recordHistory(ctx, a.tx, a.collection, r, op, raw, by)
}

func DeclareApp(ctx context.Context, tx *sql.Tx, app int64, d Declaration, actor int64) error {
	if err := d.checkIn(true); err != nil {
		return err
	}
	var id, version int64
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT id, version, declaration FROM record_collections WHERE app_id = ? AND name = ?`, app, AppCollection).
		Scan(&id, &version, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		next, err := json.Marshal(stored{Declaration: d})
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration, created_by)
			SELECT a.space_id, s.generation, a.id, ?, 1, ?, ? FROM apps a JOIN spaces s ON s.id = a.space_id WHERE a.id = ?
			RETURNING id`, AppCollection, string(next), nullID(actor), app).Scan(&id); err != nil {
			return err
		}
		return history(ctx, tx, id, 1, "declare", "", next, actor)
	}
	if err != nil {
		return err
	}
	var old stored
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		return err
	}
	st := old.superseded(d)
	if same, err := sameStored(old, st); err != nil || same {
		return err
	}
	next, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE record_collections SET version = version + 1, declaration = ?,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, string(next), id); err != nil {
		return err
	}
	return history(ctx, tx, id, version+1, "change", "", next, actor)
}

func (old stored) superseded(next Declaration) stored {
	removed := maps.Clone(old.Removed)
	if removed == nil {
		removed = map[string]Field{}
	}
	maps.Copy(removed, old.Fields)
	for name := range next.Fields {
		delete(removed, name)
	}
	return stored{Declaration: next, Removed: removed}.tidy()
}

func sameStored(a, b stored) (bool, error) {
	var x, y any
	for _, p := range []struct {
		from stored
		to   *any
	}{{a, &x}, {b, &y}} {
		raw, err := json.Marshal(p.from)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(raw, p.to); err != nil {
			return false, err
		}
	}
	return reflect.DeepEqual(x, y), nil
}

func MoveApp(ctx context.Context, tx *sql.Tx, app int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE record_collections
		SET space_id = (SELECT a.space_id FROM apps a WHERE a.id = record_collections.app_id),
		    space_generation = (SELECT s.generation FROM apps a JOIN spaces s ON s.id = a.space_id WHERE a.id = record_collections.app_id)
		WHERE app_id = ?`, app)
	return err
}

func PurgeAppRecords(ctx context.Context, tx *sql.Tx, ids []int64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	scope := ` IN (SELECT r.id FROM records r JOIN record_collections c ON c.id = r.collection_id
		WHERE r.deleted_at IS NOT NULL AND c.app_id IS NOT NULL AND c.name = '` + AppCollection + `' AND r.id IN (SELECT value FROM json_each(?)))`
	if _, err := tx.ExecContext(ctx, `DELETE FROM record_history WHERE record_id`+scope, string(list)); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM records WHERE id`+scope, string(list))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
