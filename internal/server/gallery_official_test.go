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

func newOfficialGallery(t *testing.T) *officialGallery {
	t.Helper()
	g := &officialGallery{feed: newGalleryFeed(t), dir: t.TempDir()}
	if err := os.CopyFS(g.dir, os.DirFS("../../gallery")); err != nil {
		t.Fatal(err)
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
	day := time.Now().UTC().AddDate(0, 0, 7).Format(time.DateOnly)
	quote := map[string]any{"number": "T-001", "client": "Sample Bakery", "title": "Shop sign", "included": "- One sign", "total": 480, "currency": "EUR", "valid_until": day, "status": "draft"}
	booking := map[string]any{"what": "Blue room", "who": "Sample team", "on": day, "starts": "10:00", "ends": "11:00", "people": 4, "status": "booked"}
	customer := map[string]any{"name": "Sample Bakery", "person": "Ana Example", "status": "active", "next_contact": day, "next_topic": "Spring order"}
	entry := map[string]any{"title": "Spring opening", "channel": "email", "status": "ready", "publish_on": day, "body": "- Open again"}
	request := map[string]any{"subject": "Broken handle", "customer": "Sample Guest", "urgency": "urgent", "status": "open", "answer_by": day}
	supplier := map[string]any{"name": "Sample Paper", "supplies": "Paper bags", "status": "active", "terms": "Minimum 500", "review_on": day}
	cases := []struct {
		app, add, open, change, again string
		row, changed                  map[string]any
		othersChange                  int
	}{
		{"quotes-en", "add_quote", "open_quote", "mark_sent", "", quote, map[string]any{"status": "sent"}, http.StatusOK},
		{"quotes-pt-br", "add_quote", "open_quote", "mark_sent", "", quote, map[string]any{"status": "sent"}, http.StatusOK},
		{"bookings-en", "add_booking", "open_booking", "set_attendance", "rebook", booking, map[string]any{"status": "attended"}, http.StatusUnprocessableEntity},
		{"bookings-pt-br", "add_booking", "open_booking", "set_attendance", "rebook", booking, map[string]any{"status": "attended"}, http.StatusUnprocessableEntity},
		{"customers-en", "add_customer", "open_customer", "save_customer", "", customer, customer, http.StatusOK},
		{"customers-pt-br", "add_customer", "open_customer", "save_customer", "", customer, customer, http.StatusOK},
		{"content-calendar-en", "add_entry", "open_entry", "save_entry", "", entry, entry, http.StatusOK},
		{"content-calendar-pt-br", "add_entry", "open_entry", "save_entry", "", entry, entry, http.StatusOK},
		{"support-requests-en", "add_request", "open_request", "save_request", "", request, request, http.StatusOK},
		{"support-requests-pt-br", "add_request", "open_request", "save_request", "", request, request, http.StatusOK},
		{"suppliers-en", "add_supplier", "open_supplier", "save_supplier", "", supplier, supplier, http.StatusOK},
		{"suppliers-pt-br", "add_supplier", "open_supplier", "save_supplier", "", supplier, supplier, http.StatusOK},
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

			act(s.carol.cookie, c.add, c.row, http.StatusForbidden)
			act(s.bob.cookie, c.add, c.row, http.StatusOK)
			seen := records(s.carol.cookie)
			if len(seen) != 1 {
				t.Fatalf("a viewer reads %d records, want 1", len(seen))
			}
			record := seen[0].(map[string]any)["id"]
			change := maps.Clone(c.changed)
			change["id"] = record
			act(s.carol.cookie, c.open, map[string]any{"id": record}, http.StatusOK)
			act(s.carol.cookie, c.change, change, http.StatusForbidden)
			act(s.alice.cookie, c.change, change, c.othersChange)
			act(s.bob.cookie, c.change, change, http.StatusOK)
			call(s.alice.cookie, "/publish", publish, http.StatusForbidden)
			if c.again == "" {
				return
			}
			moved := maps.Clone(c.row)
			moved["id"], moved["on"] = record, time.Now().UTC().AddDate(0, 0, 14).Format(time.DateOnly)
			act(s.bob.cookie, c.again, moved, http.StatusOK)
			after := records(s.bob.cookie)[0].(map[string]any)["data"].(map[string]any)
			if after["on"] != moved["on"] || after["status"] != "booked" {
				t.Fatalf("a booking moved after it was attended = %v", after)
			}
		})
	}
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
