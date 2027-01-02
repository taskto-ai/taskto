package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/retention"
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

func (w AppWrite) check() error {
	set := 0
	for _, n := range []int64{w.Integration, w.Effect, w.Publication} {
		if n > 0 {
			set++
		}
	}
	if w.By < 0 || w.Integration < 0 || w.Effect < 0 || w.Publication < 0 || set > 1 ||
		!shownText(w.Token) || len(w.Token) > maxToken || (w.Action != "" && !actionPattern.MatchString(w.Action)) {
		return refuse("", BadActor)
	}
	return nil
}

func (w AppWrite) who() who {
	at := w.At
	if at == "" {
		at = retention.Stamp(time.Now())
	}
	by := who{user: nullID(w.By), via: ViaApp, token: nullText(w.Token), action: nullText(w.Action),
		effect: nullID(w.Effect), publication: nullID(w.Publication), at: at}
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
	space, generation   int64
	reserve             func(int) error
}

func OpenApp(ctx context.Context, tx *sql.Tx, app int64, reserve func(n int) error) (AppRecords, error) {
	a := AppRecords{tx: tx, reserve: reserve}
	var archived sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT c.id, c.version, c.space_id, c.space_generation, s.archived_at
		FROM record_collections c JOIN spaces s ON s.id = c.space_id AND s.generation = c.space_generation
		WHERE c.app_id = ? AND c.name = ?`, app, AppCollection).
		Scan(&a.collection, &a.version, &a.space, &a.generation, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return AppRecords{}, ErrNoAppCollection
	}
	if err != nil {
		return AppRecords{}, err
	}
	if archived.Valid {
		return AppRecords{}, ErrForbidden
	}
	return a, nil
}

func (a AppRecords) by(ctx context.Context, w AppWrite) (who, error) {
	if err := w.check(); err != nil {
		return who{}, err
	}
	if w.Publication != 0 {
		var found bool
		err := a.tx.QueryRowContext(ctx, `SELECT 1 FROM publications WHERE id = ? AND space_id = ? AND space_generation = ?`,
			w.Publication, a.space, a.generation).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return who{}, refuse("", BadPublication)
		}
		if err != nil {
			return who{}, err
		}
	}
	return w.who(), nil
}

func (a AppRecords) current(ctx context.Context, id, version int64, deleted bool) (string, error) {
	var raw string
	err := a.tx.QueryRowContext(ctx, `SELECT data FROM records WHERE id = ? AND collection_id = ? AND version = ?
		AND (deleted_at IS NOT NULL) = ?`, id, a.collection, version-1, deleted).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrRecordNotFound
	}
	return raw, err
}

func (a AppRecords) reserved(n int) error {
	if a.reserve == nil {
		return nil
	}
	return a.reserve(n)
}

func (a AppRecords) Create(ctx context.Context, raw string, w AppWrite) (int64, error) {
	by, err := a.by(ctx, w)
	if err != nil {
		return 0, err
	}
	if err := a.reserved(2 * len(raw)); err != nil {
		return 0, err
	}
	r := Record{Version: 1}
	if err := a.tx.QueryRowContext(ctx, `INSERT INTO records (collection_id, data, declared, created_by, created_at, updated_at,
		created_via, created_token, created_action, created_system, created_publication,
		updated_by, updated_via, updated_token, updated_action, updated_system)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, a.collection, raw, a.version, by.user, by.at, by.at,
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
	by, err := a.by(ctx, w)
	if err != nil {
		return err
	}
	old, err := a.current(ctx, id, version, false)
	if err != nil || old == raw {
		return err
	}
	if err := a.reserved(2 * len(raw)); err != nil {
		return err
	}
	return a.changed(ctx, id, version, "update", by, `UPDATE records SET data = ?, declared = ?, version = ?, updated_at = ?,
		updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?, updated_system = ?, updated_effect = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NULL RETURNING created_by, data`,
		raw, a.version, version, by.at, by.user, by.via, by.token, by.action, by.system, by.effect, id, a.collection, version-1)
}

type AppUpdate struct {
	ID      int64  `json:"id"`
	Version int64  `json:"version"`
	Data    string `json:"data"`
}

const appUpdateBatch = 500

func (a AppRecords) UpdateAll(ctx context.Context, updates []AppUpdate, w AppWrite) error {
	by, err := a.by(ctx, w)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(updates, appUpdateBatch) {
		if err := a.updateBatch(ctx, batch, by); err != nil {
			return err
		}
	}
	return nil
}

func (a AppRecords) updateBatch(ctx context.Context, batch []AppUpdate, by who) error {
	size := 0
	for _, u := range batch {
		size += 2 * len(u.Data)
	}
	if err := a.reserved(size); err != nil {
		return err
	}
	list, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	res, err := a.tx.ExecContext(ctx, `UPDATE records SET data = u.value ->> '$.data', declared = ?, version = u.value ->> '$.version', updated_at = ?,
		updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?, updated_system = ?, updated_effect = ?
		FROM json_each(?) u
		WHERE records.id = u.value ->> '$.id' AND +records.collection_id = ? AND +records.version = (u.value ->> '$.version') - 1 AND +records.deleted_at IS NULL`,
		a.version, by.at, by.user, by.via, by.token, by.action, by.system, by.effect, string(list), a.collection)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != int64(len(batch)) {
		return ErrRecordNotFound
	}
	if _, err := a.tx.ExecContext(ctx, `INSERT INTO record_history
		(record_id, collection_id, op, data, version, created_by, actor, via, token, action, system, effect, publication, at)
		SELECT r.id, r.collection_id, 'update', r.data, r.version, r.created_by, ?, ?, ?, ?, ?, ?, ?, ?
		FROM json_each(?) u CROSS JOIN records r ON r.id = u.value ->> '$.id'`,
		by.user, by.via, by.token, by.action, by.system, by.effect, by.publication, by.at, string(list)); err != nil {
		return err
	}
	for _, u := range batch {
		if u.Version > MaxRevisions {
			if err := trimHistory(ctx, a.tx, a.collection, u.ID, u.Version); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a AppRecords) Delete(ctx context.Context, id, version int64, w AppWrite) error {
	by, err := a.by(ctx, w)
	if err != nil {
		return err
	}
	return a.changed(ctx, id, version, "delete", by, `UPDATE records SET version = ?, deleted_at = ?, deleted_by = ?,
		deleted_via = ?, deleted_token = ?, deleted_action = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NULL RETURNING created_by, data`,
		version, by.at, by.user, by.via, by.token, by.action, id, a.collection, version-1)
}

func (a AppRecords) Restore(ctx context.Context, id, version int64, w AppWrite) error {
	raw, err := a.current(ctx, id, version, true)
	if err != nil {
		return err
	}
	return a.RestoreAs(ctx, id, version, raw, w)
}

func (a AppRecords) RestoreAs(ctx context.Context, id, version int64, raw string, w AppWrite) error {
	by, err := a.by(ctx, w)
	if err != nil {
		return err
	}
	old, err := a.current(ctx, id, version, true)
	if err != nil {
		return err
	}
	size := len(raw)
	if raw != old {
		size = 2 * len(raw)
	}
	if err := a.reserved(size); err != nil {
		return err
	}
	return a.changed(ctx, id, version, "restore", by, `UPDATE records SET declared = CASE WHEN data = ? THEN declared ELSE ? END, data = ?, version = ?, deleted_at = NULL, deleted_by = NULL,
		deleted_via = NULL, deleted_token = NULL, deleted_action = NULL, updated_at = ?,
		updated_by = ?, updated_via = ?, updated_token = ?, updated_action = ?, updated_system = ?, updated_effect = ?
		WHERE id = ? AND collection_id = ? AND version = ? AND deleted_at IS NOT NULL RETURNING created_by, data`,
		raw, a.version, raw, version, by.at, by.user, by.via, by.token, by.action, by.system, by.effect, id, a.collection, version-1)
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
		return ErrNoAppCollection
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
	if err != nil {
		return 0, err
	}
	return int(n), nil
}
