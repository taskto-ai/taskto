package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func (w *world) formApp(u *user, s access.Space, publish bool) App {
	w.e.t.Helper()
	def := example(w.e.t)
	def.Components = nil
	def.Screens = publicFormFixture().Screens
	def.Entry = "form"
	for i := range def.Collection.Fields {
		if def.Collection.Fields[i].Name != "description" {
			def.Collection.Fields[i].Required, def.Collection.Fields[i].RequiredWhen = false, nil
		}
	}
	for i, c := range def.Screens[0].Components {
		def.Screens[0].Components[i] = []byte(strings.ReplaceAll(strings.ReplaceAll(string(c), "/draft/name", "/draft/description"), `"name":{"path"`, `"description":{"path"`))
	}
	def.Actions["save"] = publicFormFixture().Actions["save"]
	rec := u.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Private app name", "definition": def})
	expect(w.e.t, rec, http.StatusCreated)
	a := decode[App](w.e.t, rec)
	if publish {
		a = w.publish(u, s, a)
	}
	return a
}

func (w *world) formView(a App, screen string) (PublicFormView, error) {
	var view PublicFormView
	err := w.e.s.write(context.Background(), func(tx *sql.Tx) error {
		var e error
		view, e = w.e.s.PublicFormTx(context.Background(), tx, w.shared.ID, a.ID, screen)
		return e
	})
	return view, err
}

func TestPublicFormViewHoldsTheScreenAndItsFieldsOnly(t *testing.T) {
	w := newWorld(t)
	a := w.formApp(w.alice, w.shared, true)
	w.add(w.alice, w.shared, w.editable(w.alice, w.shared), "other app's row", "5")

	view, err := w.formView(a, "form")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if len(view.Fields) != 1 || view.Fields[0].Name != "description" || len(view.Components) != 4 {
		t.Fatalf("view = %s", raw)
	}
	for _, leak := range []string{"amount", "Private app name", "other app's row", "roles"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the view says %q: %s", leak, raw)
		}
	}
}

func TestPublicFormViewRefusesWhatIsNotAPublishedForm(t *testing.T) {
	w := newWorld(t)
	live := w.formApp(w.alice, w.shared, true)
	draft := w.formApp(w.alice, w.shared, false)

	if _, err := w.formView(live, "missing"); !errors.Is(err, ErrNotPublicForm) {
		t.Errorf("a screen the app lacks: %v", err)
	}
	if _, err := w.formView(draft, "form"); !errors.Is(err, ErrNotPublished) {
		t.Errorf("an unpublished app: %v", err)
	}
	if _, err := w.formView(App{ID: live.ID + 1000}, "form"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no app: %v", err)
	}
	if _, err := w.e.db.Exec(`UPDATE apps SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, live.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.formView(live, "form"); !errors.Is(err, ErrOffline) {
		t.Errorf("an offline app: %v", err)
	}
	other := w.alicePrivate
	if err := w.e.s.write(context.Background(), func(tx *sql.Tx) error {
		_, e := w.e.s.PublicFormTx(context.Background(), tx, other.ID, live.ID, "form")
		return e
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an app through another space: %v", err)
	}
}

func TestThePublicFormListRefusesASpaceThatWasReplacedAfterTheRequestWasAdmitted(t *testing.T) {
	w := newWorld(t)
	a := w.formApp(w.alice, w.shared, true)
	current, err := w.e.s.access.Check(context.Background(), w.alice.id, w.shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := w.e.s.PublicForms(context.Background(), current, Actor{UserID: w.alice.id}, a.ID); err != nil || len(list.Screens) != 1 {
		t.Fatalf("the current space: %+v, %v", list, err)
	}
	older := current
	older.Generation--
	if _, err := w.e.s.PublicForms(context.Background(), older, Actor{UserID: w.alice.id}, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a space from before its replacement: %v", err)
	}
	other := current
	other.WorkspaceID++
	if _, err := w.e.s.PublicForms(context.Background(), other, Actor{UserID: w.alice.id}, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a space of another workspace: %v", err)
	}
}
