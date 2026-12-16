package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
)

type galleryFeed struct {
	t       *testing.T
	srv     *httptest.Server
	pub     ed25519.PublicKey
	priv    ed25519.PrivateKey
	mu      sync.Mutex
	files   map[string][]byte
	asked   int
	arrived chan struct{}
	hold    chan struct{}
}

func newGalleryFeed(t *testing.T) *galleryFeed {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &galleryFeed{t: t, pub: pub, priv: priv, files: map[string][]byte{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *galleryFeed) serve(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/gallery/")
	f.mu.Lock()
	body, ok := f.files[name]
	hold, arrived := f.hold, f.arrived
	if name == "catalog.json" {
		f.asked++
	}
	f.mu.Unlock()
	if name == "catalog.json" && hold != nil {
		arrived <- struct{}{}
		<-hold
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

func (f *galleryFeed) catalogFetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

func (f *galleryFeed) service(db *sql.DB) *gallery.Service {
	f.t.Helper()
	client := gallery.NewClient(egress.Any)
	client.Transport.(*http.Transport).TLSClientConfig = f.srv.Client().Transport.(*http.Transport).TLSClientConfig
	svc, err := gallery.New(db, gallery.Options{URL: f.srv.URL + "/gallery/", Keys: []ed25519.PublicKey{f.pub}, Client: client})
	if err != nil {
		f.t.Fatal(err)
	}
	return svc
}

func (f *galleryFeed) publish(sequence int64, signedBy ed25519.PrivateKey, ids ...string) {
	f.t.Helper()
	template, err := os.ReadFile("../apps/templates/inspection.json")
	if err != nil {
		f.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(template, &doc); err != nil {
		f.t.Fatal(err)
	}
	entries := []map[string]any{}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		doc["id"], doc["version"], doc["name"], doc["description"] = id, 1, "App "+id, "What "+id+" does"
		raw, err := json.Marshal(doc)
		if err != nil {
			f.t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		path := fmt.Sprintf("apps/%s-1.json", id)
		f.files[path] = raw
		entries = append(entries, map[string]any{"id": id, "version": 1, "name": "App " + id, "description": "What " + id + " does",
			"recommended_space": "shared", "categories": []string{"office"}, "min_template_version": 1, "path": path,
			"sha256": hex.EncodeToString(sum[:]), "size": len(raw)})
	}
	now := time.Now().UTC()
	catalog, err := json.Marshal(map[string]any{"format": 1, "sequence": sequence, "published_at": now.Add(-time.Hour).Format(time.RFC3339),
		"expires_at": now.Add(48 * time.Hour).Format(time.RFC3339), "apps": entries})
	if err != nil {
		f.t.Fatal(err)
	}
	f.files["catalog.json"] = catalog
	f.files["catalog.json.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(signedBy, catalog)))
}

func galleryStack(t *testing.T, feed *galleryFeed) *stack {
	t.Helper()
	return newStackDB(t, func(o *Options, db *sql.DB) {
		o.Auth.WorkspaceCreation = "anyone"
		o.Gallery = feed.service(db)
	})
}

func galleryPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/app-gallery", ws) }

func galleryApps(body map[string]any) []string {
	var ids []string
	for _, a := range body["apps"].([]any) {
		ids = append(ids, a.(map[string]any)["id"].(string))
	}
	return ids
}

func TestAppGalleryListsTheServersCatalogToEveryMemberAndOnlyAsSummaries(t *testing.T) {
	feed := newGalleryFeed(t)
	feed.publish(4, feed.priv, "crm", "stock")
	s := galleryStack(t, feed)
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")

	code, body := s.browser(s.bob.cookie, http.MethodGet, galleryPath(s.one), nil)
	if code != http.StatusOK || body["status"] != "stale" || len(galleryApps(body)) != 0 {
		t.Fatalf("before any refresh: %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, galleryPath(s.one)+"/refresh", map[string]any{}); code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("refresh: %d %v", code, body)
	}
	asked := feed.catalogFetches()

	var seen []string
	for _, c := range []struct {
		who string
		ws  int64
	}{{s.bob.cookie, s.one}, {s.carol.cookie, s.one}, {s.alice.cookie, s.two}, {s.bob.cookie, bobs}} {
		code, body := s.browser(c.who, http.MethodGet, galleryPath(c.ws), nil)
		if code != http.StatusOK || body["status"] != "ok" || body["sequence"] != float64(4) || strings.Join(galleryApps(body), ",") != "crm,stock" {
			t.Fatalf("workspace %d: %d %v: every workspace of the server holds the one catalog", c.ws, code, body)
		}
		app := body["apps"].([]any)[0].(map[string]any)
		for _, key := range []string{"template", "definition", "sha256", "path", "size", "url"} {
			if _, ok := app[key]; ok {
				t.Fatalf("the summary carries %q: %v", key, app)
			}
		}
		if app["name"] != "App crm" || app["recommended_space"] != "shared" || app["integrations"] == nil || app["captures"] == nil || app["widgets"] == nil {
			t.Fatalf("summary = %v", app)
		}
		seen = append(seen, fmt.Sprint(body["apps"]))
	}
	if seen[0] != seen[1] || seen[0] != seen[2] || seen[0] != seen[3] {
		t.Fatalf("two members saw different apps: %v", seen)
	}
	if n := feed.catalogFetches(); n != asked {
		t.Fatalf("listing fetched the gallery %d times", n-asked)
	}

	if code, _ := s.browser(s.carol.cookie, http.MethodGet, galleryPath(s.two), nil); code != http.StatusNotFound {
		t.Fatalf("a person outside the workspace: %d", code)
	}
	if code, _ := s.browser("", http.MethodGet, galleryPath(s.one), nil); code != http.StatusUnauthorized {
		t.Fatalf("no login: %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM apps`); n != 0 {
		t.Fatalf("%d apps exist: a listing installs nothing", n)
	}
}

func TestOnlyTheOperatorRefreshesTheGallery(t *testing.T) {
	feed := newGalleryFeed(t)
	feed.publish(1, feed.priv, "crm")
	s := galleryStack(t, feed)
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	path := galleryPath(s.one) + "/refresh"

	for name, c := range map[string]struct {
		cookie string
		path   string
		want   int
		code   string
	}{
		"a member":                          {s.bob.cookie, path, http.StatusForbidden, ""},
		"an admin of a workspace they made": {s.bob.cookie, galleryPath(bobs) + "/refresh", http.StatusForbidden, "operator_only"},
		"a person outside the workspace":    {s.carol.cookie, galleryPath(s.two) + "/refresh", http.StatusNotFound, ""},
		"nobody signed in":                  {"", path, http.StatusUnauthorized, ""},
	} {
		code, body := s.browser(c.cookie, http.MethodPost, c.path, map[string]any{})
		if code != c.want || (c.code != "" && body["code"] != c.code) {
			t.Fatalf("%s: %d %v", name, code, body)
		}
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, path, nil); code == http.StatusOK {
		t.Fatalf("a GET refreshed")
	}
	if n := feed.catalogFetches(); n != 0 || s.auditCount("app_gallery_refreshed") != 0 {
		t.Fatalf("a refused request fetched %d times and audited %d", n, s.auditCount("app_gallery_refreshed"))
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	if code, _ := s.api(token, http.MethodPost, path, map[string]any{}); code == http.StatusOK || feed.catalogFetches() != 0 {
		t.Fatalf("an access token refreshed: %d", code)
	}

	if code, body := s.browser(s.alice.cookie, http.MethodPost, galleryPath(s.two)+"/refresh", map[string]any{}); code != http.StatusOK || body["sequence"] != float64(1) {
		t.Fatalf("operator: %d %v", code, body)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'app_gallery_refreshed' AND actor_id = ? AND workspace_id = ? AND target_type = 'workspace' AND target_id = ?`,
		s.alice.id, s.two, s.two).Scan(&details); err != nil || details != `{"sequence":1}` {
		t.Fatalf("audit row: %q %v", details, err)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{}); code != http.StatusOK || s.auditCount("app_gallery_refreshed") != 2 {
		t.Fatalf("the same catalog again: %d, %d events: each refresh the operator asked for is one event", code, s.auditCount("app_gallery_refreshed"))
	}
}

func TestAFailedRefreshShowsItsCodeToOperatorsOnlyAndAuditsNothing(t *testing.T) {
	feed := newGalleryFeed(t)
	s := galleryStack(t, feed)
	path := galleryPath(s.one)

	if code, body := s.browser(s.alice.cookie, http.MethodPost, path+"/refresh", map[string]any{}); code != http.StatusBadGateway || body["code"] != "gallery_unreachable" {
		t.Fatalf("nothing published: %d %v", code, body)
	}
	_, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if body["status"] != "error" || body["last_error"] != "gallery_unreachable" {
		t.Fatalf("operator: %v", body)
	}
	_, body = s.browser(s.bob.cookie, http.MethodGet, path, nil)
	if body["status"] != "error" || body["last_error"] != nil {
		t.Fatalf("member: %v", body)
	}

	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	feed.publish(2, other, "crm")
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path+"/refresh", map[string]any{}); code != http.StatusUnprocessableEntity || body["code"] != "gallery_signature_invalid" {
		t.Fatalf("bad signature: %d %v", code, body)
	}

	feed.publish(5, feed.priv, "crm")
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path+"/refresh", map[string]any{}); code != http.StatusOK || body["last_error"] != nil {
		t.Fatalf("good: %d %v", code, body)
	}
	feed.publish(3, feed.priv, "stock")
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path+"/refresh", map[string]any{}); code != http.StatusUnprocessableEntity || body["code"] != "gallery_rollback" {
		t.Fatalf("older: %d %v", code, body)
	}
	_, body = s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if body["status"] != "stale" || body["last_error"] != "gallery_rollback" || strings.Join(galleryApps(body), ",") != "crm" {
		t.Fatalf("operator after a refusal: %v: the stored catalog stays", body)
	}
	_, body = s.browser(s.bob.cookie, http.MethodGet, path, nil)
	if body["status"] != "stale" || body["last_error"] != nil || strings.Join(galleryApps(body), ",") != "crm" {
		t.Fatalf("member after a refusal: %v", body)
	}
	if n := s.auditCount("app_gallery_refreshed"); n != 1 {
		t.Fatalf("%d audit events, want the one successful refresh", n)
	}
}

func TestARefreshWhileAnotherRunsIsRefusedAndFetchesNothing(t *testing.T) {
	feed := newGalleryFeed(t)
	feed.publish(1, feed.priv, "crm")
	feed.arrived, feed.hold = make(chan struct{}, 4), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(feed.hold) }) }
	t.Cleanup(release)
	s := galleryStack(t, feed)
	path := galleryPath(s.one) + "/refresh"

	first := make(chan int, 1)
	go func() {
		code, _ := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{})
		first <- code
	}()
	select {
	case <-feed.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the first refresh did not reach the gallery")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, galleryPath(s.two)+"/refresh", map[string]any{}); code != http.StatusConflict || body["code"] != "gallery_refresh_running" {
		t.Fatalf("a second refresh: %d %v", code, body)
	}
	if n := feed.catalogFetches(); n != 1 {
		t.Fatalf("the catalog was fetched %d times", n)
	}
	release()
	select {
	case code := <-first:
		if code != http.StatusOK {
			t.Fatalf("the first refresh = %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first refresh did not end")
	}
	if n := s.auditCount("app_gallery_refreshed"); n != 1 {
		t.Fatalf("%d audit events, want 1", n)
	}
}

func TestWithNoGalleryTheListIsOffAndARefreshIsRefused(t *testing.T) {
	s := newStack(t)
	code, body := s.browser(s.bob.cookie, http.MethodGet, galleryPath(s.one), nil)
	if code != http.StatusOK || body["status"] != "off" || len(galleryApps(body)) != 0 || body["sequence"] != float64(0) {
		t.Fatalf("list: %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, galleryPath(s.one)+"/refresh", map[string]any{}); code != http.StatusConflict || body["code"] != "gallery_off" {
		t.Fatalf("refresh: %d %v", code, body)
	}
	if n := s.auditCount("app_gallery_refreshed"); n != 0 {
		t.Fatalf("%d audit events", n)
	}
}

func TestSkillGalleryInstallsCopiesWithScopePermissions(t *testing.T) {
	feed := newGalleryFeed(t)
	s := galleryStack(t, feed)
	feed.publish(1, feed.priv, "stock")
	if _, err := feed.service(s.db).Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO gallery_skills (id,version,title,description,categories,body,sha256) VALUES ('sales-email',1,'Sales email','Write an email','[]','Write clearly',?)`, fmt.Sprintf("%x", sha256.Sum256([]byte("Write clearly")))); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/workspaces/%d/skill-gallery/sales-email/install", s.one)
	install := func(cookie string, body map[string]any, want int) map[string]any {
		t.Helper()
		code, result := s.browser(cookie, http.MethodPost, path, body)
		if code != want {
			t.Fatalf("install = %d %v, want %d", code, result, want)
		}
		return result
	}
	first := install(s.bob.cookie, map[string]any{"scope": "user"}, 201)
	second := install(s.bob.cookie, map[string]any{"scope": "user"}, 201)
	if first["name"] != "sales-email" || second["name"] != "sales-email-2" || first["origin"] != "gallery:sales-email@1" {
		t.Fatalf("copies: %v %v", first, second)
	}
	install(s.bob.cookie, map[string]any{"scope": "space", "space_id": s.team}, 201)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	install(s.carol.cookie, map[string]any{"scope": "space", "space_id": s.team}, 403)
	install(s.bob.cookie, map[string]any{"scope": "space", "space_id": s.secret}, 404)
	install(s.bob.cookie, map[string]any{"scope": "workspace"}, 403)
	install(s.alice.cookie, map[string]any{"scope": "workspace"}, 201)
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'skill_created' AND json_extract(details, '$.origin_gallery') = 1`); n != 2 {
		t.Fatalf("gallery audit events = %d", n)
	}
}

func TestGallerySkillReleaseChecksScopeSourceRevisionAndEdits(t *testing.T) {
	feed := newGalleryFeed(t)
	s := galleryStack(t, feed)
	feed.publish(1, feed.priv, "stock")
	state, err := feed.service(s.db).Refresh(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const body = "Use a shell script with a web API key."
	s.exec(`INSERT INTO gallery_skills(id,version,title,description,categories,body,sha256) VALUES('format-table',1,'Table','Make a table','[]',?,?)`, body, fmt.Sprintf("%x", sha256.Sum256([]byte(body))))
	gallery := fmt.Sprintf("/api/workspaces/%d/skill-gallery", s.one)
	path := gallery + "/format-table/install"
	code, listed := s.browser(s.bob.cookie, http.MethodGet, gallery, nil)
	if code != 200 || listed["skills"].([]any)[0].(map[string]any)["body"] != body {
		t.Fatal(code, listed)
	}
	install := func(cookie string, scope string, space, replace int64, folder *string, revision string, want int) map[string]any {
		t.Helper()
		req := map[string]any{"scope": scope, "revision": revision, "folder": folder, "replace": replace}
		if space != 0 {
			req["space_id"] = space
		}
		code, got := s.browser(cookie, http.MethodPost, path, req)
		if code != want {
			t.Fatalf("%v = %d %v, want %d", req, code, got, want)
		}
		return got
	}
	rev := state.CatalogSHA256
	repo := "repo"
	bad := "../repo"
	install(s.bob.cookie, "folder", s.team, 0, &bad, rev, 404)
	install(s.bob.cookie, "space", s.team, 0, &repo, rev, 400)
	install(s.bob.cookie, "folder", s.team, 0, &repo, "stale", 409)
	install(s.carol.cookie, "folder", s.team, 0, &repo, rev, 404)
	folder := install(s.bob.cookie, "folder", s.team, 0, &repo, rev, 201)
	if folder["enabled"] != false || folder["origin"] != "repo/.agents/skills/format-table/SKILL.md" || s.scalar("SELECT count(*) FROM folder_skills") != 0 {
		t.Fatal(folder)
	}
	install(s.bob.cookie, "folder", s.team, 0, &repo, rev, 409)
	team := id(install(s.bob.cookie, "space", s.team, 0, nil, rev, 201)["id"])
	mine := id(install(s.bob.cookie, "user", 0, 0, nil, rev, 201)["id"])
	install(s.bob.cookie, "space", s.team, team, nil, rev, 409)
	s.exec("UPDATE gallery_skills SET version=2,title='New table'")
	s.exec("UPDATE skills SET enabled=0 WHERE id=?", team)
	install(s.bob.cookie, "user", 0, team, nil, rev, 404)
	install(s.carol.cookie, "user", 0, mine, nil, rev, 404)
	install(s.bob.cookie, "workspace", 0, team, nil, rev, 403)
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, s.mySkills(s.one, fmt.Sprintf("/%d", mine)), map[string]any{"body": "local"}); code != 200 {
		t.Fatal(code)
	}
	install(s.bob.cookie, "user", 0, mine, nil, rev, 409)
	if s.auditCount("skill_updated") != 0 {
		t.Fatal("refusal audited")
	}
	updated := install(s.bob.cookie, "space", s.team, team, nil, rev, 201)
	if updated["enabled"] != false || id(updated["id"]) != team || updated["title"] != "New table" || updated["origin"] != "gallery:format-table@2" || s.auditCount("skill_updated") != 1 {
		t.Fatal(updated)
	}
	s.exec("UPDATE gallery_skills SET version=3")
	s.exec("UPDATE skills SET origin='gallery:format-table@2#other' WHERE id=?", team)
	install(s.bob.cookie, "space", s.team, team, nil, rev, 409)
	s.exec("UPDATE gallery_state SET key_id='0000000000000000'")
	install(s.bob.cookie, "user", 0, 0, nil, rev, 409)
	s.exec("UPDATE gallery_state SET key_id=?,expires_at='2000-01-01T00:00:00Z'", state.KeyID)
	install(s.bob.cookie, "user", 0, 0, nil, rev, 409)
}
