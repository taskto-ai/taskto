package apps

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

type fakeGallery map[string][]byte

func (f fakeGallery) GalleryTemplate(_ context.Context, id string, _ *sql.Tx) (GalleryFile, error) {
	raw, ok := f[id]
	if !ok {
		return GalleryFile{}, ErrGalleryNotFound
	}
	var tpl Template
	_ = json.Unmarshal(raw, &tpl)
	return GalleryFile{Raw: raw, Sequence: int64(tpl.Version), Version: tpl.Version, Source: strings.Repeat("a", 64), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
}

func TestGalleryInstallChecksAccessAndStoredDefinition(t *testing.T) {
	w := newWorld(t)
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	gallery := fakeGallery{}
	for _, tpl := range templates {
		tpl.TemplateVersion = TemplateVersion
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
			tpl.TemplateVersion = TemplateVersion
			gallery[tpl.ID], _ = json.Marshal(tpl)
		}
	}
	rec := w.alice.do(http.MethodPost, path("expense-tracker"), body)
	expect(t, rec, http.StatusCreated)
	app := decode[App](t, rec)
	if app.Origin != "gallery:expense-tracker@4" || app.Live != nil || app.Rows != 0 || !app.UnpublishedChanges {
		t.Fatalf("installed app = %+v", app)
	}
	read := w.view(w.alice, w.shared, app)
	if read.Origin != app.Origin {
		t.Fatalf("read origin = %q, want %q", read.Origin, app.Origin)
	}
}

func TestParseTemplateRejectsInvalidRoles(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"installer", "members"} {
		for _, role := range []access.AppRole{"unknown", access.AppBuilder} {
			t.Run(list+"/"+string(role), func(t *testing.T) {
				tpl := all[0]
				tpl.TemplateVersion = TemplateVersion
				tpl.Roles = &TemplateRoles{
					Installer: []access.AppRole{access.AppBuilder, access.AppPublisher},
					Members:   []access.AppRole{access.AppBuilder},
				}
				if list == "installer" {
					tpl.Roles.Installer = append(tpl.Roles.Installer, role)
				} else {
					tpl.Roles.Members = append(tpl.Roles.Members, role)
				}
				raw, err := json.Marshal(tpl)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := ParseTemplate(raw); err == nil || !strings.Contains(err.Error(), "roles."+list) {
					t.Fatalf("ParseTemplate returned %v for %s role %q", err, list, role)
				}
			})
		}
	}
}

func TestPermissionTemplateNameUsesTheInstalledSource(t *testing.T) {
	w := newWorld(t)
	tpl := bundledTemplate(t, "reminders")
	tpl.Name, tpl.TemplateVersion = "From the gallery", TemplateVersion
	raw, err := json.Marshal(tpl)
	if err != nil {
		t.Fatal(err)
	}
	gallery := fakeGallery{tpl.ID: raw}
	s := w.e.s.WithGallery(gallery)
	for _, tc := range []struct{ locale, want string }{
		{"", "Reminders"},
		{"en", "Reminders"},
		{"pt-BR", "Lembretes"},
	} {
		app := w.mustInstall(w.alice, w.alicePrivate, tpl.ID, map[string]any{"locale": tc.locale})
		if got := s.TemplateName(t.Context(), nil, tpl.ID, tc.locale, false); got != tc.want || got != app.Name {
			t.Errorf("locale %q: prompt %q, installed %q, want %q", tc.locale, got, app.Name, tc.want)
		}
	}
	if got := s.TemplateName(t.Context(), nil, tpl.ID, "", true); got != tpl.Name {
		t.Fatalf("gallery name = %q, want %q", got, tpl.Name)
	}
	if s.TemplateName(t.Context(), nil, tpl.ID, "pt-BR", true) != "" || s.TemplateName(t.Context(), nil, tpl.ID, "pt", false) != "" {
		t.Fatal("guessed a name for an unsupported locale")
	}
	gallery[tpl.ID] = []byte(`{"name":"not a valid template"}`)
	if s.TemplateName(t.Context(), nil, tpl.ID, "", true) != "" || s.TemplateName(t.Context(), nil, "missing", "", false) != "" {
		t.Fatal("named a missing or invalid template")
	}
}
