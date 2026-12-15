package apps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPublicFormInsertBindingFieldsAndHistory(t *testing.T) {
	w := newWorld(t)
	def := example(t)
	for i := range def.Collection.Fields {
		def.Collection.Fields[i].Required = false
	}
	form := publicFormFixture()

	for i, c := range form.Screens[0].Components {
		form.Screens[0].Components[i] = []byte(strings.ReplaceAll(strings.ReplaceAll(string(c), "/draft/name", "/draft/description"), `"name":{"path"`, `"description":{"path"`))
	}
	def.Components = nil
	def.Screens = form.Screens
	def.Entry = "form"
	def.Actions["save"] = form.Actions["save"]
	rec := w.alice.do(http.MethodPost, appsPath(w.shared, ""), map[string]any{"name": "Form", "definition": def})
	expect(t, rec, http.StatusCreated)
	app := w.publish(w.alice, w.shared, decode[App](t, rec))
	other := w.editable(w.alice, w.shared)
	var publication int64
	err := w.e.db.QueryRow(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title) SELECT workspace_id, id, generation, 'app_form', ?, 'test-hash', 'hint', 'Contact' FROM spaces WHERE id = ? RETURNING id`, fmt.Sprintf("%d:form", app.ID), w.shared.ID).Scan(&publication)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(appID int64, screen string, values map[string]any) (int64, error) {
		var id int64
		err := w.e.s.write(context.Background(), func(tx *sql.Tx) error {
			var e error
			id, e = w.e.s.insertPublicFormTx(context.Background(), tx, publication, w.shared.ID, appID, screen, values)
			return e
		})
		return id, err
	}
	if _, err := insert(other.ID, "form", map[string]any{"description": "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other app: %v", err)
	}
	if _, err := insert(app.ID, "other", map[string]any{"description": "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other screen: %v", err)
	}
	if _, err := insert(app.ID, "form", map[string]any{"description": "x", "amount": 10.0}); !errors.Is(err, ErrSystemField) {
		t.Fatalf("extra field: %v", err)
	}
	id, err := insert(app.ID, "form", map[string]any{"description": "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	h := decode[History](t, w.history(w.alice, w.shared, app, id))
	if len(h.History) != 1 || h.History[0].By == nil || h.History[0].By.System == nil || *h.History[0].By.System != (SystemAuthor{Kind: SystemKindPublication, ID: publication, Name: "Contact"}) || h.Record.CreatedBy.System == nil {
		t.Fatalf("history: %+v", h)
	}
	var actor, pub sql.NullInt64
	if err := w.e.db.QueryRow(`SELECT actor, publication FROM record_history WHERE record_id = ?`, id).Scan(&actor, &pub); err != nil || actor.Valid || !pub.Valid || pub.Int64 != publication {
		t.Fatalf("attribution: %v %v %v", actor, pub, err)
	}
	if _, err := w.e.db.Exec(`UPDATE record_history SET publication = ? WHERE record_id = ?`, publication, id); err == nil {
		t.Fatal("history was mutable")
	}
	if _, err := w.e.db.Exec(`UPDATE record_history SET publication = NULL WHERE record_id = ?`, id); err == nil {
		t.Fatal("publication attribution could be cleared directly")
	}
	if _, err := w.e.db.Exec(`DELETE FROM publications WHERE id = ?`, publication); err != nil {
		t.Fatal(err)
	}
	if err := w.e.db.QueryRow(`SELECT publication FROM record_history WHERE record_id = ?`, id).Scan(&pub); err != nil || pub.Valid {
		t.Fatalf("deleted publication attribution: %v %v", pub, err)
	}
}

func TestAPublicFormShowingAFieldOutsideTheActionsWritesStoresNothing(t *testing.T) {
	w := newWorld(t)
	def := example(t)
	for i := range def.Collection.Fields {
		def.Collection.Fields[i].Required = false
	}
	form := publicFormFixture()
	for i, c := range form.Screens[0].Components {
		form.Screens[0].Components[i] = []byte(strings.ReplaceAll(strings.ReplaceAll(string(c), "/draft/name", "/draft/description"), `"name":{"path"`, `"description":{"path"`))
	}
	def.Components = nil
	def.Screens = form.Screens
	def.Entry = "form"
	save := form.Actions["save"]
	save.Writes = []string{"amount"}
	def.Actions["save"] = save
	rec := w.alice.do(http.MethodPost, appsPath(w.shared, ""), map[string]any{"name": "Form", "definition": def})
	expect(t, rec, http.StatusCreated)
	app := w.publish(w.alice, w.shared, decode[App](t, rec))
	var publication int64
	err := w.e.db.QueryRow(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title) SELECT workspace_id, id, generation, 'app_form', ?, 'test-hash', 'hint', 'Contact' FROM spaces WHERE id = ? RETURNING id`, fmt.Sprintf("%d:form", app.ID), w.shared.ID).Scan(&publication)
	if err != nil {
		t.Fatal(err)
	}
	err = w.e.s.write(context.Background(), func(tx *sql.Tx) error {
		_, e := w.e.s.insertPublicFormTx(context.Background(), tx, publication, w.shared.ID, app.ID, "form", map[string]any{"description": "Hello"})
		return e
	})
	if err == nil {
		t.Fatal("a form input outside the action's writes was stored")
	}
	var rows int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows, %v", rows, err)
	}
}
