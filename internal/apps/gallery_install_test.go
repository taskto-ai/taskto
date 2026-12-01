package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

type fakeGallery map[string][]byte

func (f fakeGallery) GalleryTemplate(_ context.Context, id string) ([]byte, error) {
	raw, ok := f[id]
	if !ok {
		return nil, ErrGalleryNotFound
	}
	return raw, nil
}

func TestGalleryInstallChecksAccessAndStoredDefinition(t *testing.T) {
	w := newWorld(t)
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	gallery := fakeGallery{}
	for _, tpl := range templates {
		raw, err := json.Marshal(tpl)
		if err != nil {
			t.Fatal(err)
		}
		gallery[tpl.ID] = raw
	}
	w.e.s.WithGallery(gallery)
	path := func(id string) string {
		return fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/%s/install", w.ws, w.shared.ID, id)
	}
	body := map[string]any{}
	expect(t, w.bob.do(http.MethodPost, path("expense-tracker"), body), http.StatusForbidden)
	expect(t, w.mallory.do(http.MethodPost, path("expense-tracker"), body), http.StatusNotFound)
	expectCode(t, w.alice.do(http.MethodPost, path("missing"), body), http.StatusNotFound, "app_gallery_not_found")
	expectCode(t, w.alice.do(http.MethodPost, path("inspection"), body), http.StatusBadRequest, "app_template_board")
	gallery["expense-tracker"] = []byte(`{"id":"expense-tracker"}`)
	expect(t, w.alice.do(http.MethodPost, path("expense-tracker"), body), http.StatusInternalServerError)
	for _, tpl := range templates {
		if tpl.ID == "expense-tracker" {
			gallery[tpl.ID], _ = json.Marshal(tpl)
		}
	}
	rec := w.alice.do(http.MethodPost, path("expense-tracker"), body)
	expect(t, rec, http.StatusCreated)
	app := decode[App](t, rec)
	if app.Live != nil || app.Rows != 0 || !app.UnpublishedChanges {
		t.Fatalf("installed app = %+v", app)
	}
}
