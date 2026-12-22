package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/quota"
)

func notesDef(t *testing.T, kind string, fields ...string) Definition {
	t.Helper()
	raw, err := json.Marshal(retypeApp(kind))
	if err != nil {
		t.Fatal(err)
	}
	var def Definition
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	if fields != nil {
		var kept []Field
		for _, f := range def.Collection.Fields {
			for _, name := range fields {
				if f.Name == name {
					kept = append(kept, f)
				}
			}
		}
		def.Collection.Fields = kept
	}
	return def
}

func (w *world) collectionOf(a App) (fields, removed string, version int64) {
	w.e.t.Helper()
	if err := w.e.db.QueryRow(`
		SELECT json_extract(declaration, '$.fields'), coalesce(json_extract(declaration, '$.removed'), '{}'), version
		FROM record_collections WHERE app_id = ? AND name = 'records'`, a.ID).Scan(&fields, &removed, &version); err != nil {
		w.e.t.Fatal(err)
	}
	return fields, removed, version
}

func declaredFields(t *testing.T, def Definition) string {
	t.Helper()
	raw, err := json.Marshal(def.Collection.Declaration().Fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		t.Fatal(err)
	}
	l, _ := json.Marshal(x)
	r, _ := json.Marshal(y)
	return string(l) == string(r)
}

func (w *world) mustDeclare(a App, def Definition, why string) {
	w.e.t.Helper()
	if fields, _, _ := w.collectionOf(a); !sameJSON(w.e.t, fields, declaredFields(w.e.t, def)) {
		w.e.t.Fatalf("%s: collection declares %s, want %s", why, fields, declaredFields(w.e.t, def))
	}
}

func TestAnAppsCollectionFollowsItsDraftUntilPublishedAndThenItsLiveRelease(t *testing.T) {
	w := newWorld(t)
	s := w.alicePrivate
	photo, text, signature := notesDef(t, "attachment"), notesDef(t, "string"), notesDef(t, "signature")
	rec := w.alice.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Notes", "definition": photo})
	expect(t, rec, http.StatusCreated)
	a := decode[App](t, rec)
	w.mustDeclare(a, photo, "a new draft")

	a = w.mustPatchDraft(w.alice, s, a, text)
	w.mustDeclare(a, text, "an edited draft never published")

	a = w.publish(w.alice, s, a)
	_, _, published := w.collectionOf(a)
	w.mustDeclare(a, text, "the first release")

	a = w.mustPatchDraft(w.alice, s, a, signature)
	if _, _, v := w.collectionOf(a); v != published {
		t.Fatalf("a draft after publishing moved the collection to version %d from %d", v, published)
	}
	w.mustDeclare(a, text, "a draft after publishing")

	expect(t, w.tryPublish(w.alice, s, a, SchemaChange{ChangeFieldTypeChanged, "sig"}), http.StatusOK)
	w.mustDeclare(a, signature, "the second release")

	a = w.view(w.alice, s, a)
	expect(t, w.tryRollback(w.alice, s, a, 1), http.StatusOK)
	w.mustDeclare(a, text, "a rollback to the first release")
}

func TestAReleaseThatDropsAFieldKeepsItsValuesHiddenNotDeleted(t *testing.T) {
	w := newWorld(t)
	s := w.alicePrivate
	full := notesDef(t, "string")
	rec := w.alice.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Notes", "definition": full})
	expect(t, rec, http.StatusCreated)
	a := w.publish(w.alice, s, decode[App](t, rec))
	expect(t, w.insert(w.alice, s, a, map[string]any{"title": "kept", "sig": "hidden value"}), http.StatusOK)
	id := w.latest(a)

	short := notesDef(t, "string", "title")
	a = w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), short)
	expect(t, w.tryPublish(w.alice, s, a, SchemaChange{ChangeFieldRemoved, "sig"}), http.StatusOK)

	w.mustDeclare(a, short, "a release without the field")
	if _, removed, _ := w.collectionOf(a); !strings.Contains(removed, `"sig"`) {
		t.Fatalf("removed = %s", removed)
	}
	var data string
	if err := w.e.db.QueryRow(`SELECT data FROM records WHERE id = ?`, id).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, "hidden value") {
		t.Fatalf("the dropped field's value was deleted: %s", data)
	}
}

func (w *world) nothingHeld(q *quota.Service) bool {
	w.e.t.Helper()
	ctx := context.Background()
	var u quota.Report
	var err error
	dbtest.Apart(func() { u, err = q.Usage(ctx, w.ws) })
	if err != nil {
		w.e.t.Fatal(err)
	}
	q.SetLimits(quota.Limits{Workspace: u.Total + 1})
	defer q.SetLimits(quota.Limits{Workspace: 1 << 40})
	dbtest.Apart(func() {
		var r *quota.Reservation
		r, err = q.ReserveDB(ctx, w.shared, 1)
		r.Release()
	})
	return err == nil
}

func TestAWriteHoldsItsQuotaOnlyUntilItsTransactionEnds(t *testing.T) {
	w := newWorld(t)
	q := quota.New(w.e.db, quota.Limits{Workspace: 1 << 40}, nil)
	w.e.s.WithQuota(q)
	w.add(w.alice, w.shared, w.sharedApp, "lunch", "5")
	if !w.nothingHeld(q) {
		t.Fatal("a committed write still holds quota")
	}
	ctx := context.Background()
	refused := errors.New("refused")
	err := w.e.s.write(ctx, func(tx *sql.Tx) error {
		recs, err := w.e.s.records(ctx, tx, w.sharedApp.ID)
		if err != nil {
			return err
		}
		if _, err := recs.Create(ctx, `{"description":"gone","amount":1}`, byPerson(now(), Actor{UserID: w.alice.id}, "")); err != nil {
			return err
		}
		if w.nothingHeld(q) {
			t.Error("a write holds no quota while its transaction is open")
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if !w.nothingHeld(q) {
		t.Fatal("a rolled back write still holds quota")
	}

	tx, err := w.e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	recs, err := w.e.s.records(ctx, tx, w.sharedApp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recs.Create(ctx, `{"description":"form","amount":1}`, byPerson(now(), Actor{UserID: w.alice.id}, "")); err != nil {
		t.Fatal(err)
	}
	if !w.nothingHeld(q) {
		t.Fatal("a write in another's transaction holds quota it can never commit")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
