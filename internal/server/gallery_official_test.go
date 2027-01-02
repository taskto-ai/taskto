package server

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/gallery"
)

type officialGallery struct {
	feed     *galleryFeed
	s        *stack
	dir      string
	manifest map[string]any
}

func officialGallerySource(t *testing.T) string {
	t.Helper()
	source := os.Getenv("TASKTO_GALLERY_SOURCE")
	if source == "" {
		t.Skip("TASKTO_GALLERY_SOURCE names no checkout of the official gallery's repository")
	}
	return source
}

func newOfficialGallery(t *testing.T) *officialGallery {
	t.Helper()
	source := officialGallerySource(t)
	g := &officialGallery{feed: newGalleryFeed(t), dir: t.TempDir()}
	for _, part := range []string{"manifest.json", "apps", "skills"} {
		from := filepath.Join(source, part)
		info, err := os.Stat(from)
		if err != nil {
			t.Fatal(err)
		}
		if info.IsDir() {
			err = os.CopyFS(filepath.Join(g.dir, part), os.DirFS(from))
		} else {
			var raw []byte
			if raw, err = os.ReadFile(from); err == nil {
				err = os.WriteFile(filepath.Join(g.dir, part), raw, 0o600)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(g.dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &g.manifest); err != nil {
		t.Fatal(err)
	}
	g.s = newStackDB(t, func(o *Options, db *sql.DB) {
		if err := apps.New(db, access.New(db, nil)).EnableReminders(o.Scheduler); err != nil {
			t.Fatal(err)
		}
		o.Gallery = g.feed.service(db)
	})
	return g
}

func (g *officialGallery) release(t *testing.T, sequence int) string {
	t.Helper()
	now := time.Now().UTC()
	g.manifest["sequence"] = sequence
	g.manifest["published_at"] = now.Add(-time.Hour).Format(time.RFC3339)
	g.manifest["expires_at"] = now.Add(time.Hour).Format(time.RFC3339)
	raw, err := json.Marshal(g.manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(g.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	catalog, err := gallery.Build(root, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	g.feed.files["catalog.json"] = catalog
	g.feed.files["catalog.json.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(g.feed.priv, catalog)))
	for _, pattern := range []string{"apps/*.json", "skills/*.md"} {
		files, err := filepath.Glob(filepath.Join(g.dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			g.feed.files[filepath.Base(filepath.Dir(file))+"/"+filepath.Base(file)] = body
		}
	}
	state, err := g.feed.service(g.s.db).Refresh(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state.CatalogSHA256
}

func (g *officialGallery) version(t *testing.T, kind, name string) int {
	t.Helper()
	for _, v := range g.manifest[kind].([]any) {
		if entry := v.(map[string]any); entry["id"] == name {
			return int(entry["version"].(float64))
		}
	}
	t.Fatalf("%s is not in the manifest's %s", name, kind)
	return 0
}

func TestOfficialAppsWorkForAnEditorAndHoldAViewer(t *testing.T) {
	g := newOfficialGallery(t)
	s := g.s
	g.release(t, 1)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	cases := []struct {
		app, thing, save, mark, status, again string
		othersChange                          int
	}{
		{"quotes-en", "quote", "save_quote", "mark_sent", "sent", "", http.StatusOK},
		{"quotes-pt-br", "quote", "save_quote", "mark_sent", "sent", "", http.StatusOK},
		{"bookings-en", "booking", "save_booking", "set_attendance", "attended", "rebook", http.StatusUnprocessableEntity},
		{"bookings-pt-br", "booking", "save_booking", "set_attendance", "attended", "rebook", http.StatusUnprocessableEntity},
		{"customers-en", "customer", "save_customer", "", "", "", http.StatusOK},
		{"customers-pt-br", "customer", "save_customer", "", "", "", http.StatusOK},
		{"content-calendar-en", "entry", "save_entry", "set_status", "published", "", http.StatusOK},
		{"content-calendar-pt-br", "entry", "save_entry", "set_status", "published", "", http.StatusOK},
		{"support-requests-en", "request", "save_request", "set_status", "solved", "", http.StatusOK},
		{"support-requests-pt-br", "request", "save_request", "set_status", "solved", "", http.StatusOK},
		{"suppliers-en", "supplier", "save_supplier", "", "", "", http.StatusOK},
		{"suppliers-pt-br", "supplier", "save_supplier", "", "", "", http.StatusOK},
	}
	tried := []string{}
	for _, c := range cases {
		tried = append(tried, c.app)
	}
	for _, v := range g.manifest["apps"].([]any) {
		if name := v.(map[string]any)["id"].(string); !slices.Contains(tried, name) {
			t.Errorf("%s is in the manifest and nobody tries it here", name)
		}
	}
	for _, c := range cases {
		t.Run(c.app, func(t *testing.T) {
			install := fmt.Sprintf("/api/workspaces/%d/spaces/%d/app-gallery/%s/install", s.one, s.team, c.app)
			if code, body := s.browser(s.carol.cookie, http.MethodPost, install, map[string]any{}); code != http.StatusForbidden {
				t.Fatalf("a viewer installs = %d %v", code, body)
			}
			code, made := s.browser(s.bob.cookie, http.MethodPost, install, map[string]any{})
			if code != http.StatusCreated || made["origin"] != fmt.Sprintf("gallery:%s@%d", c.app, g.version(t, "apps", c.app)) {
				t.Fatalf("install = %d %v", code, made)
			}
			appID := id(made["id"])
			base := fmt.Sprintf("%s/%d", s.apps(s.one, s.team), appID)
			call := func(cookie, path string, body any, want int) map[string]any {
				t.Helper()
				code, got := s.browser(cookie, http.MethodPost, base+path, body)
				if code != want {
					t.Fatalf("%s = %d %v, want %d", path, code, got, want)
				}
				return got
			}
			act := func(cookie, name string, context map[string]any, want int) {
				t.Helper()
				call(cookie, "/actions", apps.ClientAction{Name: name, SurfaceID: apps.SurfaceID(appID), SourceComponentID: "test", Context: context}, want)
			}
			records := func(cookie string) []any {
				t.Helper()
				code, got := s.browser(cookie, http.MethodGet, base+"/records", nil)
				if code != http.StatusOK {
					t.Fatalf("records = %d %v", code, got)
				}
				return got["records"].([]any)
			}
			publish := map[string]any{"version": made["version"], "acknowledge": []any{}}
			call(s.carol.cookie, "/publish", publish, http.StatusForbidden)
			call(s.bob.cookie, "/preview", map[string]any{}, http.StatusOK)
			if n := len(records(s.bob.cookie)); n != 0 {
				t.Fatalf("%d records before anyone added one", n)
			}
			call(s.bob.cookie, "/publish", publish, http.StatusOK)

			definition := g.definition(t, c.app)
			stored := func(cookie string) (any, map[string]any) {
				t.Helper()
				all := records(cookie)
				if len(all) != 1 {
					t.Fatalf("%d records, want 1", len(all))
				}
				record := all[0].(map[string]any)
				return record["id"], record["data"].(map[string]any)
			}
			holds := func(when string, want map[string]any) {
				t.Helper()
				_, data := stored(s.carol.cookie)
				for field, value := range want {
					if field != "id" && !reflect.DeepEqual(data[field], value) {
						t.Errorf("%s: %s = %v, want %v", when, field, data[field], value)
					}
				}
			}
			remove := "delete_" + c.thing
			if c.thing == "booking" {
				remove = "cancel_booking"
			}

			row := definition.fill(t, "add_"+c.thing, 0)
			act(s.carol.cookie, "add_"+c.thing, row, http.StatusForbidden)
			act(s.bob.cookie, "add_"+c.thing, row, http.StatusOK)
			holds("added", row)
			record, _ := stored(s.carol.cookie)
			act(s.carol.cookie, "open_"+c.thing, map[string]any{"id": record}, http.StatusOK)

			change := definition.fill(t, c.save, 1)
			for field, value := range change {
				if reflect.DeepEqual(row[field], value) {
					t.Fatalf("the edit leaves %s at %v", field, value)
				}
			}
			change["id"] = record
			act(s.carol.cookie, c.save, change, http.StatusForbidden)
			holds("after a viewer's edit", row)
			act(s.alice.cookie, c.save, change, c.othersChange)
			act(s.bob.cookie, c.save, change, http.StatusOK)
			holds("edited", change)
			call(s.alice.cookie, "/publish", publish, http.StatusForbidden)

			if c.mark != "" {
				mark := map[string]any{"id": record, "status": c.status}
				act(s.carol.cookie, c.mark, mark, http.StatusForbidden)
				act(s.bob.cookie, c.mark, mark, http.StatusOK)
				holds("marked", mark)
			}
			if c.again != "" {
				moved := definition.fill(t, c.again, 2)
				moved["id"] = record
				act(s.bob.cookie, c.again, moved, http.StatusOK)
				holds("moved", moved)
				holds("moved", map[string]any{"status": "booked"})
			}

			_, before := stored(s.bob.cookie)
			act(s.carol.cookie, remove, map[string]any{"id": record}, http.StatusForbidden)
			holds("after a viewer's delete", before)
			editor := s.alice.cookie
			if c.othersChange != http.StatusOK {
				act(editor, remove, map[string]any{"id": record}, c.othersChange)
				editor = s.bob.cookie
			}
			act(editor, remove, map[string]any{"id": record}, http.StatusOK)
			if n := len(records(s.bob.cookie)); n != 0 {
				t.Fatalf("%d records after an editor deleted the only one", n)
			}
		})
	}
}

type officialDefinition struct {
	Collection struct {
		Fields []struct {
			Name    string   `json:"name"`
			Type    string   `json:"type"`
			Options []string `json:"options"`
		} `json:"fields"`
	} `json:"collection"`
	Screens []struct {
		Name       string           `json:"name"`
		Components []map[string]any `json:"components"`
	} `json:"screens"`
}

func (g *officialGallery) definition(t *testing.T, app string) officialDefinition {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(g.dir, "apps", fmt.Sprintf("%s-%d.json", app, g.version(t, "apps", app))))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Definition officialDefinition `json:"definition"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file.Definition
}

func boundField(v any) string {
	bound, _ := v.(map[string]any)
	path, _ := bound["path"].(string)
	for _, prefix := range []string{"/draft/", "/record/"} {
		if name, found := strings.CutPrefix(path, prefix); found {
			return name
		}
	}
	return ""
}

func (d officialDefinition) fill(t *testing.T, action string, nth int) map[string]any {
	t.Helper()
	for _, screen := range d.Screens {
		var context map[string]any
		inputs := []string{}
		for _, c := range screen.Components {
			if press, ok := c["action"].(map[string]any); ok {
				if event, _ := press["event"].(map[string]any); event["name"] == action {
					context, _ = event["context"].(map[string]any)
				}
			}
			if name := boundField(c["value"]); name != "" && !strings.HasPrefix(name, "_labels/") {
				inputs = append(inputs, name)
			}
		}
		if context == nil {
			continue
		}
		row := map[string]any{}
		for field, value := range context {
			name := boundField(value)
			switch {
			case field == "id":
			case name == "":
				row[field] = value
			case name != field:
				t.Fatalf("%s saves %s as %s", action, name, field)
			default:
				row[field] = d.value(t, field, nth)
			}
		}
		for _, name := range inputs {
			if _, saved := context[name]; !saved {
				t.Fatalf("the form of %s asks for %s and doesn't save it", action, name)
			}
		}
		if len(inputs) == 0 {
			t.Fatalf("the form of %s has no field", action)
		}
		return row
	}
	t.Fatalf("no form saves with %s", action)
	return nil
}

func (d officialDefinition) value(t *testing.T, name string, nth int) any {
	t.Helper()
	for _, f := range d.Collection.Fields {
		if f.Name != name {
			continue
		}
		switch f.Type {
		case "string":
			return fmt.Sprintf("%s %d", name, nth+1)
		case "number":
			return float64(nth + 4)
		case "date":
			return time.Now().UTC().AddDate(0, 0, 7*(nth+1)).Format(time.DateOnly)
		case "time":
			return fmt.Sprintf("%02d:30", nth+10)
		case "choice":
			return f.Options[nth%len(f.Options)]
		}
		t.Fatalf("no value for %s of type %s", name, f.Type)
	}
	t.Fatalf("no field %s", name)
	return nil
}

func TestOfficialSkillsInstallUpdateAndReachTheAgent(t *testing.T) {
	g := newOfficialGallery(t)
	s := g.s
	first := g.release(t, 1)
	token, _ := s.newToken(s.bob.cookie, s.one, "reader")
	path := fmt.Sprintf("/api/workspaces/%d/skill-gallery", s.one)
	installed := map[string]int64{}
	for _, v := range g.manifest["skills"].([]any) {
		entry := v.(map[string]any)
		name := entry["id"].(string)
		code, got := s.browser(s.bob.cookie, http.MethodPost, path+"/"+name+"/install", map[string]any{"scope": "user", "revision": first})
		if code != http.StatusCreated {
			t.Fatalf("install %s = %d %v", name, code, got)
		}
		installed[name] = id(got["id"])
		version := g.version(t, "skills", name)
		body, err := os.ReadFile(filepath.Join(g.dir, "skills", fmt.Sprintf("%s-%d.md", name, version)))
		if err != nil {
			t.Fatal(err)
		}
		if read := s.toolOK(token, "read_skill", map[string]any{"name": name}); read["body"] != string(body) {
			t.Fatalf("read_skill %s = %v", name, read)
		}
		entry["version"] = float64(version + 1)
		if err := os.WriteFile(filepath.Join(g.dir, "skills", fmt.Sprintf("%s-%d.md", name, version+1)), append(body, "\nA later version.\n"...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if names := slices.Sorted(maps.Keys(installed)); len(names) == 0 || len(names) != len(g.manifest["skills"].([]any)) {
		t.Fatalf("installed %v", names)
	}
	second := g.release(t, 2)
	for name, skill := range installed {
		code, got := s.browser(s.bob.cookie, http.MethodPost, path+"/"+name+"/install", map[string]any{"scope": "user", "revision": second, "replace": skill})
		if code != http.StatusCreated || id(got["id"]) != skill {
			t.Fatalf("update %s = %d %v", name, code, got)
		}
		read := s.toolOK(token, "read_skill", map[string]any{"name": name})
		if body, _ := read["body"].(string); !strings.HasSuffix(body, "\nA later version.\n") {
			t.Fatalf("read_skill %s after the update = %v", name, read)
		}
	}
}
