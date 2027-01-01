package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/serverkey"
)

const publicOrigin = "https://taskto.example.test"

func newPublishStack(t *testing.T, publicURL string) *stack {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicURL
	})
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	return s
}

func (s *stack) setPublicLinks(cookie string, ws int64, value string) {
	s.t.Helper()
	if code, body := s.browser(cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", ws), map[string]any{"public_links": value}); code != http.StatusOK {
		s.t.Fatalf("public_links %s = %d %v", value, code, body)
	}
}

func (s *stack) publications(ws, space int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/publications%s", ws, space, tail)
}

func (s *stack) publish(cookie string, ws, space int64, subject string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, s.publications(ws, space, ""), map[string]any{"kind": "document", "subject": subject})
}

type published struct {
	id    int64
	token string
	url   string
}

func (s *stack) mustPublish(cookie string, ws, space int64, subject string) published {
	s.t.Helper()
	code, body := s.publish(cookie, ws, space, subject)
	if code != http.StatusCreated {
		s.t.Fatalf("publish %s = %d %v", subject, code, body)
	}
	url := body["url"].(string)
	return published{id: id(body["publication"].(map[string]any)["id"]), url: url, token: url[strings.LastIndex(url, "/")+1:]}
}

func (s *stack) read(token string, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.request(http.MethodGet, "/api/public/p/"+token, nil, with...)
}

func (s *stack) content(token string) string {
	s.t.Helper()
	rec := s.read(token)
	if rec.Code != http.StatusOK {
		s.t.Fatalf("public read = %d %s", rec.Code, rec.Body)
	}
	return decode(rec)["content"].(string)
}

func (s *stack) gone(token string) {
	s.t.Helper()
	rec := s.read(token)
	if rec.Code != http.StatusNotFound || decode(rec)["code"] != "publication_not_found" {
		s.t.Errorf("public read of %q = %d %s, want 404 publication_not_found", token, rec.Code, rec.Body)
	}
}

func (s *stack) edit(cookie string, ws, space int64, name, content string) {
	s.t.Helper()
	code, doc := s.browser(cookie, http.MethodGet, s.docs(ws, space)+"/"+name, nil)
	if code != http.StatusOK {
		s.t.Fatalf("read %s = %d %v", name, code, doc)
	}
	if code, body := s.browser(cookie, http.MethodPut, s.docs(ws, space)+"/"+name, map[string]any{"content": content, "base_version": doc["version"]}); code != http.StatusOK {
		s.t.Fatalf("edit %s = %d %v", name, code, body)
	}
}

func (s *stack) once(fn func()) func() {
	var once sync.Once
	return func() { once.Do(fn) }
}

func TestAWriterPublishesADocumentThatAnyoneWithTheLinkReadsAsItWas(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "plans/roadmap.md", "# Roadmap\n\nfirst draft")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "plans/roadmap.md")
	if !strings.HasPrefix(p.url, publicOrigin+"/p/") || len(p.token) != 43 {
		t.Fatalf("url = %q", p.url)
	}

	rec := s.read(p.token)
	page := decode(rec)
	if rec.Code != http.StatusOK || page["content"] != "# Roadmap\n\nfirst draft" || page["title"] != "roadmap.md" || page["kind"] != "document" {
		t.Fatalf("public read = %d %s", rec.Code, rec.Body)
	}
	for header, want := range map[string]string{"Cache-Control": "no-store", "X-Robots-Tag": "noindex, nofollow", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("a public reply sets %q", rec.Header().Get("Set-Cookie"))
	}
	if _, has := page["space_id"]; has || strings.Contains(rec.Body.String(), "Team") || strings.Contains(rec.Body.String(), "Bob") {
		t.Errorf("the public page says more than the snapshot: %s", rec.Body)
	}
	withSession := s.read(p.token, sameOrigin(s.carol.cookie))
	if withSession.Code != http.StatusOK || withSession.Header().Get("Set-Cookie") != "" {
		t.Errorf("a read with a session = %d, cookie %q", withSession.Code, withSession.Header().Get("Set-Cookie"))
	}

	s.edit(s.bob.cookie, s.one, s.team, "plans/roadmap.md", "# Roadmap\n\nsecret edit")
	if got := s.content(p.token); got != "# Roadmap\n\nfirst draft" {
		t.Fatalf("a later edit reached the public page: %q", got)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil); code != http.StatusNoContent {
		t.Fatalf("update = %d %v", code, body)
	}
	if got := s.content(p.token); got != "# Roadmap\n\nsecret edit" {
		t.Fatalf("after Update: %q", got)
	}

	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d %v", code, body)
	}
	s.gone(p.token)
	if n := s.scalar(`SELECT count(*) FROM publication_snapshots WHERE publication_id = ?`, p.id); n != 0 {
		t.Errorf("a revoked publication keeps its snapshot")
	}
	if n := s.scalar(`SELECT count(*) FROM publications WHERE id = ? AND revoked_at IS NOT NULL AND token_sealed IS NULL`, p.id); n != 1 {
		t.Errorf("a revoked publication keeps its row for the audit, without its sealed link")
	}
}

func TestTheTokenIsStoredOnlyAsAKeyedHash(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")

	plain := sha256.Sum256([]byte(p.token))
	var hash, hint string
	var sealed []byte
	if err := s.db.QueryRow(`SELECT token_hash, token_hint, token_sealed FROM publications WHERE id = ?`, p.id).Scan(&hash, &hint, &sealed); err != nil {
		t.Fatal(err)
	}
	if hash == hex.EncodeToString(plain[:]) || hash == p.token || len(hash) != 64 {
		t.Errorf("the stored hash %q is not keyed", hash)
	}
	if hint != p.token[len(p.token)-4:] || strings.Contains(string(sealed), p.token) {
		t.Errorf("hint %q, sealed holds the token: %v", hint, strings.Contains(string(sealed), p.token))
	}
	var rows int64
	if err := s.db.QueryRow(`SELECT count(*) FROM publications WHERE instr(subject || title || token_hash || token_hint, ?) > 0`, p.token).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("the token is in a publications column: %d %v", rows, err)
	}

	list := s.request(http.MethodGet, s.publications(s.one, s.team, ""), nil, sameOrigin(s.bob.cookie))
	if strings.Contains(list.Body.String(), p.token) {
		t.Errorf("a list carries the token: %s", list.Body)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"publication link": p.token})
}

func TestOnlyAWriterOfTheSpacePublishes(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.carol.cookie, s.one, s.secret, "s.md", "secret")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)

	for name, tc := range map[string]struct {
		cookie    string
		ws, space int64
		subject   string
		status    int
		code      string
	}{
		"a viewer":                        {s.carol.cookie, s.one, s.team, "a.md", http.StatusForbidden, "space_read_only"},
		"another member of the workspace": {s.bob.cookie, s.one, s.secret, "s.md", http.StatusNotFound, "space_not_found"},
		"an outsider of the workspace":    {s.alice.cookie, s.two, s.team, "a.md", http.StatusNotFound, "space_not_found"},
		"somebody else's private space":   {s.bob.cookie, s.one, s.carol.private, "a.md", http.StatusNotFound, "space_not_found"},
		"nobody signed in":                {"", s.one, s.team, "a.md", http.StatusUnauthorized, "not_logged_in"},
	} {
		code, body := s.publish(tc.cookie, tc.ws, tc.space, tc.subject)
		if code != tc.status || body["code"] != tc.code {
			t.Errorf("%s: %d %v, want %d %s", name, code, body, tc.status, tc.code)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM publications`) + s.auditCount("publication_created"); n != 0 {
		t.Fatalf("a refused publish left %d rows or events", n)
	}

	mine := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	one := s.publications(s.one, s.team, fmt.Sprintf("/%d", mine.id))
	for name, cookie := range map[string]string{"a viewer": s.carol.cookie, "nobody": ""} {
		for _, req := range []struct{ method, path string }{{http.MethodPost, one + "/update"}, {http.MethodDelete, one}, {http.MethodGet, one}} {
			if code, _ := s.browser(cookie, req.method, req.path, nil); code < 400 {
				t.Errorf("%s: %s %s = %d", name, req.method, req.path, code)
			}
		}
	}
	for _, path := range []string{
		s.publications(s.two, s.team, fmt.Sprintf("/%d", mine.id)),
		s.publications(s.one, s.secret, fmt.Sprintf("/%d", mine.id)),
	} {
		for _, method := range []string{http.MethodDelete, http.MethodGet} {
			if code, body := s.browser(s.alice.cookie, method, path, nil); code != http.StatusNotFound {
				t.Errorf("%s %s = %d %v", method, path, code, body)
			}
		}
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, path+"/update", nil); code != http.StatusNotFound {
			t.Errorf("update through %s = %d", path, code)
		}
	}
	if got := s.content(mine.token); got != "text" {
		t.Fatalf("the link was changed by a refused request: %q", got)
	}
}

func TestAWrongOrRevokedOrMalformedTokenGetsOneAnswer(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}
	live := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	flipped := live.token[:len(live.token)-1] + map[bool]string{true: "A", false: "B"}[!strings.HasSuffix(live.token, "A")]

	var first string
	for name, token := range map[string]string{
		"a revoked token":    p.token,
		"a wrong token":      flipped,
		"a malformed token":  "not_a_token-",
		"a very long token":  strings.Repeat("a", 5000),
		"another's hash":     live.token + "x",
		"a token of a space": "%20",
	} {
		rec := s.read(token)
		if rec.Code != http.StatusNotFound || decode(rec)["code"] != "publication_not_found" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if first == "" {
			first = rec.Body.String()
		}
		if rec.Body.String() != first {
			t.Errorf("%s answers %q, others %q", name, rec.Body, first)
		}
	}
	if s.content(live.token) != "text" {
		t.Fatal("the live link stopped")
	}
}

func TestPublicLinksOffStopsEveryLinkAtOnceAndRefusesNewOnes(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.bob.cookie, s.one, s.team, "b.md", "more")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")

	if code, body := s.browser(s.bob.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", s.one), map[string]any{"public_links": "off"}); code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Fatalf("a member's switch = %d %v", code, body)
	}
	if got := s.content(p.token); got != "text" {
		t.Fatalf("a refused switch changed the link: %q", got)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", s.one), map[string]any{"public_links": "sometimes"}); code != http.StatusBadRequest {
		t.Fatalf("a bad value = %d %v", code, body)
	}

	s.setPublicLinks(s.alice.cookie, s.one, "off")
	s.gone(p.token)
	code, body := s.publish(s.bob.cookie, s.one, s.team, "b.md")
	if code != http.StatusForbidden || body["code"] != "publication_public_off" {
		t.Fatalf("publish while off = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil); code != http.StatusForbidden || body["code"] != "publication_public_off" {
		t.Fatalf("update while off = %d %v", code, body)
	}
	_, list := s.browser(s.bob.cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil)
	if list["enabled"] != false {
		t.Fatalf("the list says links are possible: %v", list)
	}
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	if got := s.content(p.token); got != "text" {
		t.Fatalf("turning the switch back on: %q", got)
	}
	if n := s.auditCount("workspace_updated"); n != 3 {
		t.Errorf("%d workspace_updated events, want 3 (on, off, on)", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'workspace_updated' AND details LIKE '%public_links%'`); n != 3 {
		t.Errorf("%d of the switch's events say what changed", n)
	}
}

func TestAServerWithNoPublicAddressMakesNoLink(t *testing.T) {
	s := newPublishStack(t, "")
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	code, body := s.publish(s.bob.cookie, s.one, s.team, "a.md")
	if code != http.StatusConflict || body["code"] != "publication_no_public_url" {
		t.Fatalf("publish = %d %v", code, body)
	}
	if _, list := s.browser(s.bob.cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil); list["enabled"] != false {
		t.Fatalf("the list says links are possible: %v", list)
	}
}

func TestOnlyAMarkdownDocumentThatExistsIsPublished(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.putFile(s.bob.cookie, s.one, s.team, "notes.txt", []byte("plain"))
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	for subject, want := range map[string]string{"notes.txt": "publication_invalid", "missing.md": "doc_not_found", "../x.md": "doc_name_invalid"} {
		if code, body := s.publish(s.bob.cookie, s.one, s.team, subject); code < 400 || body["code"] != want {
			t.Errorf("%s: %d %v, want %s", subject, code, body, want)
		}
	}
	for _, req := range []map[string]any{
		{"kind": "app_form", "subject": "a.md"},
		{"kind": "document", "subject": "a.md", "title": strings.Repeat("t", 201)},
		{"kind": "document", "subject": "a.md", "title": "two\nlines"},
		{"kind": "document", "subject": ""},
	} {
		if code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), req); code != http.StatusBadRequest || body["code"] != "publication_invalid" {
			t.Errorf("%v: %d %v", req, code, body)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM publications`); n != 0 {
		t.Fatalf("%d publications of refused requests", n)
	}
	s.put(s.bob.cookie, s.one, s.team, "big.md", strings.Repeat("x", 1<<20+1))
	if code, body := s.publish(s.bob.cookie, s.one, s.team, "big.md"); code != http.StatusRequestEntityTooLarge || body["code"] != "publication_too_large" {
		t.Fatalf("a document over the limit = %d %v", code, body)
	}
}

func TestOnlyWikiDocumentsCanBePublished(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	const name = "attachments/2026-12-06/notes.md"
	s.put(s.bob.cookie, s.one, s.bob.private, name, "# My attachment")
	if code, body := s.publish(s.bob.cookie, s.one, s.bob.private, name); code != http.StatusBadRequest || body["code"] != "publication_invalid" {
		t.Fatalf("publishing a personal file = %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, name, "# Wiki asset")
	pub := s.mustPublish(s.bob.cookie, s.one, s.team, name)
	if got := s.content(pub.token); got != "# Wiki asset" {
		t.Fatalf("published wiki asset = %q", got)
	}
}

func TestADocumentHasOneLiveLinkAtATime(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	first := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if code, body := s.publish(s.bob.cookie, s.one, s.team, "a.md"); code != http.StatusConflict || body["code"] != "publication_exists" {
		t.Fatalf("a second publish = %d %v", code, body)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", first.id)), nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}
	second := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if second.token == first.token || s.content(second.token) != "text" {
		t.Fatalf("a new link after a revoke: %v", second)
	}
	s.gone(first.token)
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", first.id)), nil); code != http.StatusNotFound {
		t.Fatalf("revoking twice = %d", code)
	}
}

func TestOnlyTheCreatorOrAnAdminSeesTheLinkAgain(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.carol.id)
	one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))

	for name, cookie := range map[string]string{"the creator": s.bob.cookie, "a workspace admin": s.alice.cookie} {
		code, body := s.browser(cookie, http.MethodGet, one, nil)
		if code != http.StatusOK || body["url"] != p.url {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	if code, body := s.browser(s.carol.cookie, http.MethodGet, one, nil); code != http.StatusNotFound || strings.Contains(fmt.Sprint(body), p.token) {
		t.Errorf("another editor: %d %v", code, body)
	}
	_, list := s.browser(s.carol.cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil)
	if len(list["publications"].([]any)) != 1 || list["enabled"] != true {
		t.Errorf("an editor's list: %v", list)
	}
	s.browser(s.bob.cookie, http.MethodDelete, one, nil)
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, one, nil); code != http.StatusNotFound {
		t.Errorf("the link of a revoked publication = %d", code)
	}
}

func TestEveryPublicReadChecksTheLinkAgain(t *testing.T) {
	for name, undo := range map[string]func(s *stack){
		"the creator left the space": func(s *stack) {
			s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
		},
		"the creator left the workspace": func(s *stack) { s.removeFromWorkspace(s.bob.id) },
		"the creator's account is disabled": func(s *stack) {
			s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.bob.id)
		},
		"the creator's account is gone": func(s *stack) { s.exec(`UPDATE publications SET created_by = NULL`) },
		"the space is archived": func(s *stack) {
			s.exec(`UPDATE spaces SET archived_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.team)
		},
		"the publication is of an earlier space with this id": func(s *stack) { s.exec(`UPDATE publications SET space_generation = space_generation + 1000`) },
		"the space is removed":                                func(s *stack) { s.exec(`DELETE FROM spaces WHERE id = ?`, s.team) },
		"the workspace turned links off":                      func(s *stack) { s.exec(`UPDATE workspaces SET public_links = 'off' WHERE id = ?`, s.one) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			if s.content(p.token) != "text" {
				t.Fatal("not readable to begin with")
			}
			undo(s)
			s.gone(p.token)
		})
	}
}

func TestAPublicationIsCheckedAgainInsideTheTransactionThatWritesIt(t *testing.T) {
	cases := map[string]struct {
		change func(s *stack)
		status int
		code   string
	}{
		"the writer became a viewer": {func(s *stack) {
			s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
		}, http.StatusForbidden, "space_read_only"},
		"the writer left the space": {func(s *stack) {
			s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
		}, http.StatusNotFound, "space_not_found"},
		"the switch went off": {func(s *stack) { s.exec(`UPDATE workspaces SET public_links = 'off' WHERE id = ?`, s.one) }, http.StatusForbidden, "publication_public_off"},
		"the writer was disabled": {func(s *stack) {
			s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.bob.id)
		}, http.StatusNotFound, "space_not_found"},
	}
	for name, tc := range cases {
		t.Run("publish: "+name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
			s.hooks.BeforeBegin(s.once(func() { tc.change(s) }))
			s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "a.md"}, tc.status, tc.code)
			if n := s.scalar(`SELECT count(*) FROM publications`) + s.scalar(`SELECT count(*) FROM publication_snapshots`) + s.auditCount("publication_created"); n != 0 {
				t.Fatalf("a refused publish left %d rows or events", n)
			}
		})
		t.Run("update: "+name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			s.edit(s.bob.cookie, s.one, s.team, "a.md", "changed")
			s.hooks.BeforeBegin(s.once(func() { tc.change(s) }))
			s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, tc.status, tc.code)
			s.exec(`UPDATE workspaces SET public_links = 'on' WHERE id = ?`, s.one)
			s.exec(`INSERT OR IGNORE INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.bob.id)
			s.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
			s.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, s.bob.id)
			if got := s.content(p.token); got != "text" || s.auditCount("publication_updated") != 0 {
				t.Fatalf("a refused update changed the snapshot: %q, %d events", got, s.auditCount("publication_updated"))
			}
		})
	}
}

func TestAnUpdateOfALinkRevokedWhileItReadTheDocumentLeavesNoSnapshot(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.hooks.BeforeBegin(s.once(func() {
		if code, _ := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/publications/%d", s.one, p.id), nil); code != http.StatusNoContent {
			t.Errorf("revoke by the admin = %d", code)
		}
	}))
	s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, http.StatusNotFound, "publication_not_found")
	if n := s.scalar(`SELECT count(*) FROM publication_snapshots`); n != 0 {
		t.Fatalf("%d snapshots of a revoked publication", n)
	}
	s.gone(p.token)
	if n := s.auditCount("publication_updated"); n != 0 {
		t.Fatalf("%d update events", n)
	}
}

func TestAdminsListAndRevokeEverySharedLinkOfTheirWorkspaceAndNothingElse(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.bob.cookie, s.one, s.bob.private, "mine.md", "private text")
	shared := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	private := s.mustPublish(s.bob.cookie, s.one, s.bob.private, "mine.md")
	all := fmt.Sprintf("/api/workspaces/%d/publications", s.one)

	if code, body := s.browser(s.bob.cookie, http.MethodGet, all, nil); code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Fatalf("a member's list = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, fmt.Sprintf("%s/%d", all, shared.id), nil); code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Fatalf("a member's revoke = %d %v", code, body)
	}
	code, list := s.browser(s.alice.cookie, http.MethodGet, all, nil)
	rows := list["publications"].([]any)
	if code != http.StatusOK || list["public_links"] != "on" || len(rows) != 1 || id(rows[0].(map[string]any)["id"]) != shared.id {
		t.Fatalf("the admin's list = %d %v", code, list)
	}
	if strings.Contains(fmt.Sprint(list), shared.token) {
		t.Fatalf("the admin's list carries a token: %v", list)
	}

	other := fmt.Sprintf("/api/workspaces/%d/publications", s.two)
	if _, there := s.browser(s.alice.cookie, http.MethodGet, other, nil); len(there["publications"].([]any)) != 0 {
		t.Errorf("another workspace lists %v", there)
	}
	for name, path := range map[string]string{
		"another workspace's admin": fmt.Sprintf("%s/%d", other, shared.id),
		"a private space's link":    fmt.Sprintf("%s/%d", all, private.id),
	} {
		if code, body := s.browser(s.alice.cookie, http.MethodDelete, path, nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	if s.content(shared.token) != "text" || s.content(private.token) != "private text" {
		t.Fatal("a refused revoke stopped a link")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("%s/%d", all, shared.id), nil); code != http.StatusNoContent {
		t.Fatalf("the admin's revoke = %d", code)
	}
	s.gone(shared.token)
	if s.content(private.token) != "private text" {
		t.Fatal("the private link stopped")
	}
}

func TestOnlyThePublisherOrAnAdminUpdatesALinkAndAnyWriterWithdrawsIt(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.carol.id)
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "changed")
	one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))

	s.refused(s.carol.cookie, http.MethodPost, one+"/update", nil, http.StatusForbidden, "publication_not_publisher")
	if s.content(p.token) != "text" || s.auditCount("publication_updated") != 0 {
		t.Fatal("a writer who is not the publisher updated the link")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, one+"/update", nil); code != http.StatusNoContent {
		t.Fatalf("an admin's update = %d %v", code, body)
	}
	if s.content(p.token) != "changed" {
		t.Fatal("an admin's update changed nothing")
	}
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "again")
	if s.update(p) != http.StatusNoContent || s.content(p.token) != "again" {
		t.Fatal("the publisher could not update")
	}
	_, list := s.browser(s.carol.cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil)
	if got := list["publications"].([]any)[0].(map[string]any); got["created_by_name"] != "Bob" || strings.Contains(fmt.Sprint(got), p.token) {
		t.Fatalf("the list says %v", got)
	}
	if code, body := s.browser(s.carol.cookie, http.MethodDelete, one, nil); code != http.StatusNoContent {
		t.Fatalf("another writer's withdrawal = %d %v", code, body)
	}
	s.gone(p.token)
}

func TestAnAdminDemotedAfterAdmissionCannotUpdateAnotherPersonsLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "changed")
	s.hooks.BeforeBegin(s.once(func() { s.demote(s.alice.id) }))
	s.refused(s.alice.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, http.StatusForbidden, "publication_not_publisher")
	if s.content(p.token) != "text" || s.auditCount("publication_updated") != 0 {
		t.Fatal("a demoted admin updated another person's link")
	}
}

func TestAnAdminDemotedAfterAdmissionCannotRevokeAnotherPersonsLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.hooks.BeforeBegin(s.once(func() { s.demote(s.alice.id) }))
	s.refused(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/publications/%d", s.one, p.id), nil, http.StatusForbidden, "admin_only")
	if s.content(p.token) != "text" || s.auditCount("publication_revoked") != 0 {
		t.Fatal("a demoted admin revoked a link")
	}
}

func TestPublishingUpdatingAndRevokingAreAuditedWithoutTheLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "quarterly-plan.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "quarterly-plan.md")
	s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil)
	s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil)
	s.refused(s.carol.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil, http.StatusNotFound, "space_not_found")

	for _, action := range []string{"publication_created", "publication_updated", "publication_revoked"} {
		if n := s.auditCount(action); n != 1 {
			t.Errorf("%d %s events, want 1", n, action)
		}
		var actor, target int64
		var details string
		if err := s.db.QueryRow(`SELECT actor_id, target_id, details FROM audit_events WHERE action = ? AND target_type = 'publication' AND workspace_id = ?`, action, s.one).Scan(&actor, &target, &details); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		want := fmt.Sprintf(`{"access":"public","kind":"document","space_id":%d}`, s.team)
		if actor != s.bob.id || target != p.id || details != want {
			t.Errorf("%s: actor %d target %d details %s", action, actor, target, details)
		}
	}
	audittest.NoSecrets(t, s.db, map[string]string{"publication link": p.token, "document name": "quarterly-plan.md"})
}

func TestThePublicReadIsLimitedPerClientAndCountsUnknownTokens(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	from := func(addr string) func(*http.Request) { return func(r *http.Request) { r.RemoteAddr = addr } }

	for i := range 120 {
		token := p.token
		if i%2 == 0 {
			token = fmt.Sprintf("wrong%d", i)
		}
		if rec := s.read(token, from("192.0.2.7:1234")); rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
			t.Fatalf("read %d = %d", i, rec.Code)
		}
	}
	rec := s.read(p.token, from("192.0.2.7:1234"))
	if rec.Code != http.StatusTooManyRequests || decode(rec)["code"] != "publication_rate_limited" || rec.Header().Get("Retry-After") == "" || rec.Header().Get("Set-Cookie") != "" {
		t.Fatalf("the 121st read = %d %s", rec.Code, rec.Body)
	}
	if rec := s.read(p.token, from("192.0.2.8:1234")); rec.Code != http.StatusOK {
		t.Fatalf("another client = %d", rec.Code)
	}
}

func TestThePageOfALinkIsServedWithoutAReferrerAndOutOfSearch(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	rec := s.request(http.MethodGet, "/p/anything", nil)
	for header, want := range map[string]string{"X-Robots-Tag": "noindex, nofollow", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("the page sets %q", rec.Header().Get("Set-Cookie"))
	}
}

func TestOnlyThePageOfALinkLimitsWhereItsFrameMayGo(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	policy := func(method, path string) string {
		t.Helper()
		rec := s.request(method, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d", method, path, rec.Code)
		}
		return rec.Header().Get("Content-Security-Policy")
	}
	for _, path := range []string{"/p/" + p.token, "/p/" + p.token + "/", "/p/anything", "/p/anything/", "/p/a%2Fb", "/p/a%2Fb/"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if got := policy(method, path); got != "frame-src data:" {
				t.Errorf("%s %s has the policy %q", method, path, got)
			}
		}
		if got := s.request(http.MethodGet, path, nil).Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s has the referrer policy %q", path, got)
		}
	}
	for _, path := range []string{"/", "/w/1/home", "/w/1/knowledge", "/p/a/b"} {
		if got := policy(http.MethodGet, path); got != "" {
			t.Errorf("the app at %s has the policy %q", path, got)
		}
	}
}

func TestTheViewCountIsKeptAndNeverFailsARead(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.content(p.token)
	s.content(p.token)
	if n := s.scalar(`SELECT views FROM publications WHERE id = ?`, p.id); n != 2 {
		t.Fatalf("views = %d", n)
	}
	s.exec(`CREATE TRIGGER no_views BEFORE UPDATE OF views ON publications BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if got := s.content(p.token); got != "text" {
		t.Fatalf("a read with a failing counter = %q", got)
	}
}

func TestAChangeAndItsAuditEventAreOneTransaction(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.bob.cookie, s.one, s.team, "b.md", "other")

	s.exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'publication_%' BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if code, _ := s.publish(s.bob.cookie, s.one, s.team, "b.md"); code != http.StatusInternalServerError {
		t.Fatalf("publish with a failing audit = %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM publications`) + s.scalar(`SELECT count(*) FROM publication_snapshots`); n != 0 {
		t.Fatalf("a publish without its audit event left %d rows", n)
	}

	s.exec(`DROP TRIGGER refuse_audit`)
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "changed")
	s.exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'publication_%' BEGIN SELECT RAISE(ABORT, 'no'); END`)
	one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, one+"/update", nil); code != http.StatusInternalServerError {
		t.Fatalf("update with a failing audit = %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, one, nil); code != http.StatusInternalServerError {
		t.Fatalf("revoke with a failing audit = %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/publications/%d", s.one, p.id), nil); code != http.StatusInternalServerError {
		t.Fatalf("an admin's revoke with a failing audit = %d", code)
	}
	if got := s.content(p.token); got != "text" {
		t.Fatalf("a change whose audit failed took effect: %q", got)
	}
}

func TestAPublicationIsReachedOnlyThroughItsOwnSpace(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.secret, s.bob.id)
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	elsewhere := s.publications(s.one, s.secret, fmt.Sprintf("/%d", p.id))

	if code, body := s.browser(s.bob.cookie, http.MethodGet, elsewhere, nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
		t.Errorf("detail through another space = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, elsewhere+"/update", nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
		t.Errorf("update through another space = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, elsewhere, nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
		t.Errorf("revoke through another space = %d %v", code, body)
	}
	if s.content(p.token) != "text" || s.auditCount("publication_revoked") != 0 {
		t.Fatal("a request through another space changed the link")
	}
}

func TestARevokedPublicationIsGoneEvenIfASnapshotRemains(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil)
	s.exec(`INSERT INTO publication_snapshots (publication_id, content, source_version, removal_seq) VALUES (?, 'left behind', 'v', 0)`, p.id)
	s.gone(p.token)
}

func TestAccessTokensDoNotPublish(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, s.publications(s.one, s.team, "")},
		{http.MethodGet, s.publications(s.one, s.team, "")},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/publications", s.one)},
	} {
		code, body := s.api(token, req.method, req.path, map[string]any{"kind": "document", "subject": "a.md"})
		if code != http.StatusForbidden || body["code"] != "token_refused" {
			t.Errorf("%s %s with a token = %d %v", req.method, req.path, code, body)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM publications`); n != 0 {
		t.Fatalf("a token published %d documents", n)
	}
}

func (s *stack) version(cookie string, ws, space int64, name string) any {
	s.t.Helper()
	code, doc := s.browser(cookie, http.MethodGet, s.docs(ws, space)+"/"+name, nil)
	if code != http.StatusOK {
		s.t.Fatalf("read %s = %d %v", name, code, doc)
	}
	return doc["version"]
}

func (s *stack) wantSameAnswerAsAnUnknownLink(token string) {
	s.t.Helper()
	unknown := s.read("never-made-" + token[:10])
	got := s.read(token)
	if got.Code != http.StatusNotFound || got.Code != unknown.Code || got.Body.String() != unknown.Body.String() {
		s.t.Errorf("the link answers %d %s, an unknown one %d %s", got.Code, got.Body, unknown.Code, unknown.Body)
	}
}

func TestDeletingTheDocumentEndsItsLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	base := fmt.Sprint(s.version(s.bob.cookie, s.one, s.team, "a.md"))
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/a.md?base_version="+base, nil); code >= 300 {
		t.Fatalf("delete = %d %v", code, body)
	}
	s.wantSameAnswerAsAnUnknownLink(p.token)
	s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, http.StatusNotFound, "doc_not_found")
	s.wantSameAnswerAsAnUnknownLink(p.token)
	if n := s.scalar(`SELECT views FROM publications WHERE id = ?`, p.id); n != 0 {
		t.Errorf("a link that answered 404 counted %d views", n)
	}
}

func TestMovingTheDocumentEndsItsLink(t *testing.T) {
	for name, to := range map[string]string{"renamed": "b.md", "into a folder": "archive/a.md"} {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/a.md", map[string]any{"to": to, "base_version": s.version(s.bob.cookie, s.one, s.team, "a.md")}); code != http.StatusOK {
				t.Fatalf("move = %d %v", code, body)
			}
			s.wantSameAnswerAsAnUnknownLink(p.token)
		})
	}
}

func TestAnEndedLinkStaysEndedWhenAnotherDocumentTakesItsPath(t *testing.T) {
	ends := map[string]func(s *stack){
		"deleted": func(s *stack) {
			if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/a.md?base_version="+fmt.Sprint(s.version(s.bob.cookie, s.one, s.team, "a.md")), nil); code >= 300 {
				s.t.Fatalf("delete = %d %v", code, body)
			}
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
		},
		"moved away and back": func(s *stack) {
			for _, move := range [][2]string{{"a.md", "b.md"}, {"b.md", "a.md"}} {
				if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/"+move[0], map[string]any{"to": move[1], "base_version": s.version(s.bob.cookie, s.one, s.team, move[0])}); code != http.StatusOK {
					s.t.Fatalf("move = %d %v", code, body)
				}
			}
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			end(s)
			if code, _ := s.browser(s.bob.cookie, http.MethodGet, s.docs(s.one, s.team)+"/a.md", nil); code != http.StatusOK {
				t.Fatalf("a document is at the path again = %d", code)
			}
			one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
			s.refused(s.bob.cookie, http.MethodGet, one, nil, http.StatusNotFound, "publication_not_found")
			s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"access": "team"}, http.StatusNotFound, "publication_not_found")
			s.wantSameAnswerAsAnUnknownLink(p.token)
			s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, http.StatusNotFound, "publication_not_found")
			s.wantSameAnswerAsAnUnknownLink(p.token)
			if n := s.scalar(`SELECT views FROM publications WHERE id = ?`, p.id); n != 0 {
				t.Errorf("a link that answered 404 counted %d views", n)
			}
		})
	}
}

func TestTheListSaysWhichLinksAreEnded(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.bob.cookie, s.one, s.team, "c.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	other := s.mustPublish(s.bob.cookie, s.one, s.team, "c.md")
	ended := func() map[int64]bool {
		code, body := s.browser(s.bob.cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil)
		if code != http.StatusOK {
			s.t.Fatalf("list = %d %v", code, body)
		}
		got := map[int64]bool{}
		for _, row := range body["publications"].([]any) {
			m := row.(map[string]any)
			got[id(m["id"])] = m["ended"].(bool)
		}
		return got
	}
	if got := ended(); len(got) != 2 || got[p.id] || got[other.id] {
		t.Fatalf("live links listed as %v", got)
	}
	for _, move := range [][2]string{{"a.md", "b.md"}, {"b.md", "a.md"}} {
		if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/"+move[0], map[string]any{"to": move[1], "base_version": s.version(s.bob.cookie, s.one, s.team, move[0])}); code != http.StatusOK {
			t.Fatalf("move = %d %v", code, body)
		}
	}
	if got := ended(); !got[p.id] || got[other.id] {
		t.Fatalf("after moving away and back: %v", got)
	}
}

func TestRemovingOldVersionsDoesNotEndTheLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "first")
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "second")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/a.md", s.one, s.team), nil); code >= 300 {
		t.Fatalf("remove old versions = %d %v", code, body)
	}
	if got := s.content(p.token); got != "second" {
		t.Fatalf("after the old versions were removed: %q", got)
	}
}

func (s *stack) remove(cookie string, ws, space int64, name string) {
	s.t.Helper()
	base := fmt.Sprint(s.version(cookie, ws, space, name))
	if code, body := s.browser(cookie, http.MethodDelete, s.docs(ws, space)+"/"+name+"?base_version="+base, nil); code >= 300 {
		s.t.Fatalf("delete %s = %d %v", name, code, body)
	}
}

func (s *stack) update(p published) int {
	s.t.Helper()
	code, _ := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil)
	return code
}

func TestADocumentRemovedAndWrittenAgainBeforeTheCopyKeepsItsLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "first")
	s.remove(s.bob.cookie, s.one, s.team, "a.md")
	s.put(s.bob.cookie, s.one, s.team, "a.md", "second")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if got := s.content(p.token); got != "second" {
		t.Fatalf("the link shows %q", got)
	}
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "third")
	if code := s.update(p); code != http.StatusNoContent {
		t.Fatalf("update = %d", code)
	}
	if got := s.content(p.token); got != "third" {
		t.Fatalf("after an update the link shows %q", got)
	}
}

func TestARemovalElsewhereDoesNotTouchTheLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.put(s.bob.cookie, s.one, s.team, "b.md", "other")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.put(s.alice.cookie, s.one, s.alice.private, "a.md", "private")
	s.remove(s.alice.cookie, s.one, s.alice.private, "a.md")
	s.remove(s.bob.cookie, s.one, s.team, "b.md")
	s.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation + 1, 'a.md' FROM spaces WHERE id = ?`, s.team)
	if n := s.scalar(`SELECT count(*) FROM document_removals`); n != 3 {
		t.Fatalf("%d removals recorded, want 3", n)
	}
	if got := s.content(p.token); got != "text" {
		t.Fatalf("the link shows %q", got)
	}
	if code := s.update(p); code != http.StatusNoContent {
		t.Fatalf("update = %d", code)
	}
	s.exec(`DELETE FROM spaces WHERE id = ?`, s.alice.private)
	if n := s.scalar(`SELECT count(*) FROM document_removals`); n != 2 {
		t.Fatalf("%d removals left after a space went, want 2", n)
	}
}

func TestAnUpdateCannotMoveTheBoundaryPastAnEndedLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "first")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.hooks.BeforeBegin(s.once(func() {
		s.remove(s.bob.cookie, s.one, s.team, "a.md")
		s.put(s.bob.cookie, s.one, s.team, "a.md", "second")
	}))
	s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil, http.StatusNotFound, "publication_not_found")
	s.wantSameAnswerAsAnUnknownLink(p.token)
	if code := s.update(p); code != http.StatusNotFound {
		t.Fatalf("a second update = %d", code)
	}
	s.wantSameAnswerAsAnUnknownLink(p.token)
	if n := s.auditCount("publication_updated"); n != 0 {
		t.Fatalf("%d update events", n)
	}
}

func TestAnArchivedSpacesLinkIsGoneAndOnlyAnAdminWithdrawsIt(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team), map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive = %d %v", code, body)
	}
	s.gone(p.token)
	s.refused(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil, http.StatusForbidden, "space_archived")
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/publications/%d", s.one, p.id), nil); code != http.StatusNoContent {
		t.Fatalf("an admin's revoke = %d", code)
	}
}

func TestASpaceReplacedWhileAPublishWaitedIsNotPublishedInto(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.hooks.BeforeBegin(s.once(func() {
		s.exec(`DROP TRIGGER spaces_fixed_generation`)
		s.exec(`UPDATE spaces SET generation = generation + 1000 WHERE id = ?`, s.team)
	}))
	s.refused(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "a.md"}, http.StatusNotFound, "space_not_found")
	if n := s.scalar(`SELECT count(*) FROM publications`); n != 0 {
		t.Fatalf("%d publications into a replaced space", n)
	}
}

func TestAWriterDemotedAfterAdmissionCannotWithdrawALink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.hooks.BeforeBegin(s.once(func() {
		s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
	}))
	s.refused(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil, http.StatusForbidden, "space_read_only")
	if s.content(p.token) != "text" || s.auditCount("publication_revoked") != 0 {
		t.Fatal("a demoted writer withdrew a link")
	}
}

func TestAnAdminDemotedAfterAdmissionCannotChangeTheWorkspaceSwitch(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.exec(`UPDATE workspaces SET public_links = 'off' WHERE id = ?`, s.one)
	events := s.auditCount("workspace_updated")
	for name, body := range map[string]map[string]any{"public_links": {"public_links": "on"}, "locale": {"locale": "pt-BR"}} {
		s.hooks.BeforeBegin(s.once(func() { s.demote(s.alice.id) }))
		s.refused(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", s.one), body, http.StatusForbidden, "admin_only")
		s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.one, s.alice.id)
		if got := s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND public_links = 'off' AND locale = ''`, s.one); got != 1 {
			t.Fatalf("%s: a demoted admin changed the workspace", name)
		}
	}
	if s.auditCount("workspace_updated") != events {
		t.Fatal("a refused change recorded an event")
	}
}

func TestNoWorkspaceStartsWithPublicLinksOn(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
	})
	if n := s.scalar(`SELECT count(*) FROM workspaces WHERE public_links <> 'off'`); n != 0 {
		t.Fatalf("%d workspaces start with public links on", n)
	}
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	code, body := s.publish(s.bob.cookie, s.one, s.team, "a.md")
	if code != http.StatusForbidden || body["code"] != "publication_public_off" {
		t.Fatalf("publish in a workspace nobody switched on = %d %v", code, body)
	}
}

func TestATokenLongerThanAnyMadeIsRefusedWithoutALookup(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	looked := false
	look := func() { looked = true }
	s.hooks.BeforeQuery("FROM publications p", look)
	s.gone("not-made-but-short")
	if !looked {
		t.Fatal("a short unknown token was not looked up, so this test can't see a lookup")
	}
	looked = false
	s.hooks.BeforeQuery("FROM publications p", look)
	s.gone(strings.Repeat("a", 65))
	if looked {
		t.Fatal("a token longer than any made was looked up")
	}
}

func TestThePublicReadIsLimitedPerTokenWhoeverAsks(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	from := func(i int) func(*http.Request) {
		return func(r *http.Request) { r.RemoteAddr = fmt.Sprintf("198.51.100.%d:1234", i+1) }
	}
	for i := range 120 {
		if rec := s.read(p.token, from(i)); rec.Code != http.StatusOK {
			t.Fatalf("read %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := s.read(p.token, from(120))
	if rec.Code != http.StatusTooManyRequests || decode(rec)["code"] != "publication_rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("the 121st read of one token from another address = %d %s", rec.Code, rec.Body)
	}
	if rec := s.read("another-token", from(121)); rec.Code != http.StatusNotFound {
		t.Fatalf("another token from a new address = %d", rec.Code)
	}
}

func TestAnAdminDemotedAfterAdmissionDoesNotGetTheSealedLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.hooks.BeforeBegin(s.once(func() { s.demote(s.alice.id) }))
	code, body := s.browser(s.alice.cookie, http.MethodGet, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil)
	if code < 400 || strings.Contains(fmt.Sprint(body), p.token) {
		t.Fatalf("an admin demoted just before the secret was read got %d %v", code, body)
	}
}

func TestARefusedRequestNeverReachesThePublishingService(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	all := fmt.Sprintf("/api/workspaces/%d", s.one)

	for name, tc := range map[string]struct {
		cookie, method, path string
		body                 any
		code                 string
	}{
		"a viewer publishing":    {s.carol.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "a.md"}, "space_read_only"},
		"a viewer reading it":    {s.carol.cookie, http.MethodGet, one, nil, "space_read_only"},
		"a viewer updating":      {s.carol.cookie, http.MethodPost, one + "/update", nil, "space_read_only"},
		"a viewer withdrawing":   {s.carol.cookie, http.MethodDelete, one, nil, "space_read_only"},
		"a member listing all":   {s.bob.cookie, http.MethodGet, all + "/publications", nil, "admin_only"},
		"a member withdrawing":   {s.bob.cookie, http.MethodDelete, all + "/publications/" + fmt.Sprint(p.id), nil, "admin_only"},
		"a member of the switch": {s.bob.cookie, http.MethodPatch, all, map[string]any{"public_links": "off"}, "admin_only"},
	} {
		ran := false
		s.hooks.BeforeBegin(func() { ran = true })
		s.refused(tc.cookie, tc.method, tc.path, tc.body, http.StatusForbidden, tc.code)
		if ran {
			t.Errorf("%s: a transaction began, so the request got past admission", name)
		}
	}
	if s.content(p.token) != "text" || s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND public_links = 'on'`, s.one) != 1 {
		t.Fatal("a refused request changed something")
	}
}

func TestWorkspacePublicationRequiresCurrentBrowserMembership(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	s.put(s.bob.cookie, s.one, s.team, "team.md", "workspace text")
	code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "team.md", "access": "team"})
	if code != http.StatusCreated {
		t.Fatalf("publish = %d %v", code, body)
	}
	p := body["publication"].(map[string]any)
	url := body["url"].(string)
	token := url[strings.LastIndex(url, "/")+1:]
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.one, s.carol.id)
	for _, headers := range [][]func(*http.Request){nil, {sameOrigin(s.carol.cookie)}, {sameOrigin(s.bob.cookie), bearer("anything")}} {
		rec := s.read(token, headers...)
		if rec.Code != http.StatusUnauthorized || decode(rec)["code"] != "publication_login_required" {
			t.Fatalf("read = %d %s", rec.Code, rec.Body)
		}
	}
	const lastSeen = "2000-01-01T00:00:00.000Z"
	s.exec(`UPDATE sessions SET last_seen_at = ? WHERE user_id = ?`, lastSeen, s.bob.id)
	rec := s.read(token, sameOrigin(s.bob.cookie))
	if rec.Code != http.StatusOK || decode(rec)["content"] != "workspace text" {
		t.Fatalf("member read = %d %s", rec.Code, rec.Body)
	}
	var touched bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions WHERE user_id = ? AND last_seen_at != ?)`, s.bob.id, lastSeen).Scan(&touched); err != nil || touched {
		t.Fatalf("publication read touched the session: %v, %v", touched, err)
	}
	path := s.publications(s.one, s.team, fmt.Sprintf("/%d", id(p["id"])))
	if code, body := s.browser(s.bob.cookie, http.MethodPost, path+"/update", nil); code != http.StatusNoContent {
		t.Fatalf("update = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, path, nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d %v", code, body)
	}
	s.gone(token)
	for _, action := range []string{"publication_created", "publication_updated", "publication_revoked"} {
		if s.auditCount(action) != 1 {
			t.Fatalf("missing %s audit", action)
		}
	}
}

func TestPasswordPublicationUnlockRotationAndLimits(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "protected.md", "protected content")
	code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "protected.md", "access": "password", "password": "correct horse"})
	if code != http.StatusCreated {
		t.Fatalf("publish = %d %v", code, body)
	}
	url := body["url"].(string)
	token := url[strings.LastIndex(url, "/")+1:]
	pubID := id(body["publication"].(map[string]any)["id"])
	if rec := s.read(token); rec.Code != 401 || decode(rec)["code"] != "publication_password_required" {
		t.Fatalf("locked = %d %s", rec.Code, rec.Body)
	}
	if n := s.scalar(`SELECT count(*) FROM publications WHERE id = ? AND last_opened_at IS NOT NULL`, pubID); n != 0 {
		t.Fatal("a locked read recorded an opening")
	}
	unlock := func(password string) *httptest.ResponseRecorder {
		return s.request(http.MethodPost, "/api/public/p/"+token+"/unlock", map[string]any{"password": password}, sameOrigin(""))
	}
	if rec := unlock("incorrect"); rec.Code != 401 {
		t.Fatalf("wrong = %d", rec.Code)
	}
	rec := unlock("correct horse")
	if rec.Code != 204 || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("unlock = %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]
	readCookie := func() *httptest.ResponseRecorder { return s.read(token, func(r *http.Request) { r.AddCookie(cookie) }) }
	if rec := readCookie(); rec.Code != 200 {
		t.Fatalf("unlocked = %d", rec.Code)
	}
	path := s.publications(s.one, s.team, fmt.Sprintf("/%d", pubID))
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{"access": "password", "password": "another horse"}); code != 204 {
		t.Fatalf("rotate = %d %v", code, body)
	}
	if rec := readCookie(); rec.Code != 401 {
		t.Fatalf("old cookie = %d", rec.Code)
	}
	if s.auditCount("publication_access_changed") != 1 {
		t.Fatal("missing audit")
	}
	audittest.NoSecrets(t, s.db, map[string]string{"password": "correct horse", "rotated password": "another horse"})
	for i := 0; i < 9; i++ {
		if rec := unlock("incorrect"); rec.Code != 401 {
			t.Fatalf("wrong %d = %d", i, rec.Code)
		}
	}
	if rec := unlock("incorrect"); rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("limit = %d", rec.Code)
	}
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	s.gone(token)
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{"access": "team"}); code != 204 {
		t.Fatalf("team = %d %v", code, body)
	}
	if rec := s.read(token); rec.Code != 401 || decode(rec)["code"] != "publication_login_required" {
		t.Fatalf("team read = %d %s", rec.Code, rec.Body)
	}
}

func TestPublicationModeChangesKeepTheLinkAndUpdateItsLookup(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "access.md", "workspace text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "access.md")
	path := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	hash := func() string {
		t.Helper()
		var value string
		if err := s.db.QueryRow(`SELECT token_hash FROM publications WHERE id = ?`, p.id).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	publicHash := hash()
	for _, tc := range []struct {
		mode string
		code int
	}{{"team", http.StatusUnauthorized}, {"public", http.StatusOK}} {
		if code, body := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{"access": tc.mode}); code != http.StatusNoContent {
			t.Fatalf("change to %s = %d %v", tc.mode, code, body)
		}
		if (hash() == publicHash) != (tc.mode == "public") {
			t.Fatalf("%s uses the wrong token hash domain", tc.mode)
		}
		if code, body := s.browser(s.bob.cookie, http.MethodGet, path, nil); code != http.StatusOK || body["url"] != publicOrigin+"/p/"+p.token {
			t.Fatalf("copy after %s = %d %v", tc.mode, code, body)
		}
		if rec := s.read(p.token); rec.Code != tc.code {
			t.Fatalf("read in %s mode = %d", tc.mode, rec.Code)
		}
	}
}

func TestRemovedProtectedDocumentDoesNotRevealVisitorPolicy(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "protected.md", "text")
	code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, ""), map[string]any{"kind": "document", "subject": "protected.md", "access": "password", "password": "correct horse"})
	if code != http.StatusCreated {
		t.Fatalf("publish = %d %v", code, body)
	}
	url := body["url"].(string)
	token := url[strings.LastIndex(url, "/")+1:]
	if rec := s.read(token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("protected read = %d", rec.Code)
	}
	s.remove(s.bob.cookie, s.one, s.team, "protected.md")
	s.gone(token)
}

func TestMovingFolderEndsPublishedLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "draft/note.md", "synthetic text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "draft/note.md")
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/draft", map[string]any{"to": "final"}); code != http.StatusOK {
		t.Fatalf("move folder = %d %v", code, body)
	}
	s.gone(p.token)
	s.put(s.bob.cookie, s.one, s.team, "draft/note.md", "replacement")
	s.gone(p.token)
}

func TestOnlyPublicationDetailsCompareTheSavedDocumentWithTheSnapshot(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "plan.md", "first")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "plan.md")
	list := s.publications(s.one, s.team, "")
	one := fmt.Sprintf("%s/%d", list, p.id)
	check := func(cookie string, changed bool) {
		t.Helper()
		code, body := s.browser(cookie, http.MethodGet, one, nil)
		if code != http.StatusOK || body["source_changed"] != changed || body["url"] != p.url || body["snapshot_at"] == nil {
			t.Fatalf("detail = %d %v, want changed %v", code, body, changed)
		}
		for _, private := range []string{"source_version", "private edit", fmt.Sprint(s.version(s.bob.cookie, s.one, s.team, "plan.md"))} {
			if strings.Contains(fmt.Sprint(body), private) {
				t.Errorf("detail exposed %q", private)
			}
		}
	}
	check(s.bob.cookie, false)
	s.put(s.bob.cookie, s.one, s.team, "other.md", "unrelated")
	check(s.alice.cookie, false)
	s.edit(s.bob.cookie, s.one, s.team, "plan.md", "private edit")
	check(s.bob.cookie, true)
	check(s.alice.cookie, true)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.carol.id)
	s.refused(s.carol.cookie, http.MethodGet, one, nil, http.StatusNotFound, "publication_not_found")
	for _, path := range []string{list, fmt.Sprintf("/api/workspaces/%d/publications", s.one), "/api/public/p/" + p.token} {
		code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
		if code != http.StatusOK {
			t.Fatalf("read = %d %v", code, body)
		}
		for _, private := range []string{"source_changed", "source_version", "private edit", "snapshot_at"} {
			if strings.Contains(fmt.Sprint(body), private) {
				t.Errorf("read exposed %q", private)
			}
		}
	}
	s.edit(s.bob.cookie, s.one, s.team, "plan.md", "first")
	check(s.bob.cookie, false)
	s.edit(s.bob.cookie, s.one, s.team, "plan.md", "second")
	s.exec(`UPDATE publication_snapshots SET taken_at = '2026-01-01T00:00:00.000Z' WHERE publication_id = ?`, p.id)
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, one, map[string]any{"access": "team"}); code != http.StatusNoContent {
		t.Fatalf("switch to team = %d %v", code, body)
	}
	_, detail := s.browser(s.bob.cookie, http.MethodGet, one, nil)
	if detail["snapshot_at"] != "2026-01-01T00:00:00.000Z" || detail["source_changed"] != true {
		t.Fatalf("an access change looked like a new snapshot: %v", detail)
	}
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	if code, body := s.browser(s.alice.cookie, http.MethodPost, one+"/update", nil); code != http.StatusNoContent {
		t.Fatalf("update = %d %v", code, body)
	}
	check(s.bob.cookie, false)
}

func TestPublicationDetailRechecksBeforeReleasingTheLinkAndSourceStatus(t *testing.T) {
	for _, change := range []string{"demote", "withdraw", "remove"} {
		t.Run(change, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "first")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			s.edit(s.bob.cookie, s.one, s.team, "a.md", "second")
			one := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
			s.hooks.BeforeBegin(func() {
				s.hooks.BeforeBegin(func() {
					switch change {
					case "demote":
						s.demote(s.alice.id)
					case "withdraw":
						s.exec(`UPDATE publications SET revoked_at = 'now', token_sealed = NULL WHERE id = ?`, p.id)
					case "remove":
						s.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT space_id, space_generation, subject FROM publications WHERE id = ?`, p.id)
					}
				})
			})
			code, body := s.browser(s.alice.cookie, http.MethodGet, one, nil)
			if code < 400 || body["source_changed"] != nil || body["url"] != nil {
				t.Fatalf("detail after %s = %d %v", change, code, body)
			}
		})
	}
}

func TestLastOpenedIsOnlyOnTheAdminsSharedListAfterASuccessfulRead(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	admin := fmt.Sprintf("/api/workspaces/%d/publications", s.one)
	list := s.publications(s.one, s.team, "")
	first := func(path string) map[string]any {
		t.Helper()
		code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
		if code != http.StatusOK {
			t.Fatalf("list = %d %v", code, body)
		}
		return body["publications"].([]any)[0].(map[string]any)
	}
	before := first(admin)
	if _, ok := before["last_opened_at"]; ok {
		t.Fatal("unopened link has a last open time")
	}
	s.content(p.token)
	after := first(admin)
	if opened, ok := after["last_opened_at"].(string); !ok || !strings.HasSuffix(opened, ":00.000Z") || after["updated_at"] != before["updated_at"] || id(after["views"]) != 1 {
		t.Fatalf("after successful read: %v", after)
	}
	if _, ok := first(list)["last_opened_at"]; ok {
		t.Fatal("reader's list showed a last open time")
	}
	s.exec(`UPDATE publications SET last_opened_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, p.id)
	if rec := s.read(p.token); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "last_opened_at") {
		t.Fatalf("public reply = %d %s", rec.Code, rec.Body)
	}
	if row := first(admin); row["last_opened_at"] == "2026-01-01T00:00:00.000Z" || id(row["views"]) != 2 {
		t.Fatalf("next read: %v", row)
	}
	s.hooks.BeforeBegin(func() { s.demote(s.alice.id) })
	s.refused(s.alice.cookie, http.MethodGet, admin, nil, http.StatusForbidden, "admin_only")
}

func TestOnlyDocumentDetailOpensTheSpaceAndAnUnavailableSourceIsUnknown(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "snapshot")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	form := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
	dir := access.SpaceDir(s.dir, s.one, s.team)
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if got := s.content(p.token); got != "snapshot" {
		t.Fatalf("public copy = %q", got)
	}
	list := s.publications(s.one, s.team, "")
	for _, path := range []string{list, fmt.Sprintf("/api/workspaces/%d/publications", s.one), fmt.Sprintf("%s/%d", list, form.id)} {
		code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
		if code != http.StatusOK || body["source_changed"] != nil || body["snapshot_at"] != nil {
			t.Fatalf("read without source = %d %v", code, body)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("a public read, list or form detail opened the space")
	}
	code, body := s.browser(s.bob.cookie, http.MethodGet, fmt.Sprintf("%s/%d", list, p.id), nil)
	if code != http.StatusOK || body["url"] != p.url || body["snapshot_at"] == nil {
		t.Fatalf("document detail = %d %v", code, body)
	}
	if _, ok := body["source_changed"]; ok {
		t.Fatal("comparison with an unavailable source")
	}
}
