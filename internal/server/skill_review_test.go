package server

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
)

func TestSkillReviewPrivatePreviewApprovalInboxAndSignedRelease(t *testing.T) {
	feed := newGalleryFeed(t)
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		o.Auth.WorkspaceCreation = "anyone"
		o.Gallery = feed.service(db)
		o.Notifications, err = notifications.New(t.Context(), db, access.New(db, nil), notifications.Options{Key: key})
		if err != nil {
			t.Fatal(err)
		}
	})
	call := func(cookie, method, path string, body any, want int) map[string]any {
		t.Helper()
		code, out := s.browser(cookie, method, path, body)
		if code != want {
			t.Fatalf("%s %s = %d %v, want %d", method, path, code, out, want)
		}
		return out
	}
	private := []string{"confidential-quote", "PrivateCo", "writer@example.org", "/home/private", "do-not-copy", "https://example.org"}
	clean := func(v any) {
		t.Helper()
		text := fmt.Sprint(v)
		for _, word := range private {
			if strings.Contains(text, word) {
				t.Fatalf("private text %q in %s", word, text)
			}
		}
	}
	input := skillBody(private[0])
	input["title"] = private[1]
	input["description"] = "Send an email to " + private[2]
	input["body"] = "Summarize a report in a table. " + strings.Join(private, " ")
	mine := s.mySkills(s.one, "")
	sk := call(s.bob.cookie, "POST", mine, input, 201)
	base := fmt.Sprintf("%s/%d", mine, id(sk["id"]))
	preview := base + "/submission"
	queue := fmt.Sprintf("/api/workspaces/%d/skill-reviews", s.one)
	ops := queue + "?queue=1"
	call(s.alice.cookie, "GET", preview, nil, 404)
	call(s.carol.cookie, "GET", ops, nil, 404)
	token, _ := s.newToken(s.bob.cookie, s.one, "reader")
	if status, _ := s.api(token, "GET", preview, nil); status != 403 {
		t.Fatal(status)
	}
	out := call(s.bob.cookie, "GET", preview, nil, 200)
	clean(out)
	if !strings.Contains(fmt.Sprint(out), "table") || s.scalar("SELECT count(*) FROM gallery_reviews") != 0 {
		t.Fatal(out)
	}
	call(s.bob.cookie, "POST", preview, map[string]any{"revision": out["revision"]}, 409)
	req := map[string]any{"revision": out["revision"], "confirm": true}
	call(s.bob.cookie, "POST", preview+"?locale=pt-BR", req, 409)
	call(s.bob.cookie, "PATCH", base, map[string]any{"title": "Different private title"}, 200)
	call(s.bob.cookie, "POST", preview, req, 409)
	out = call(s.bob.cookie, "GET", preview, nil, 200)
	req["revision"] = out["revision"]
	call(s.bob.cookie, "POST", preview, req, 204)
	call(s.bob.cookie, "POST", preview, req, 409)
	if !call(s.bob.cookie, "GET", preview, nil, 200)["pending"].(bool) {
		t.Fatal("pending hidden")
	}
	if got := call(s.carol.cookie, "GET", queue, nil, 200)["reviews"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	latest := func() map[string]any {
		rows := call(s.alice.cookie, "GET", ops, nil, 200)["reviews"].([]any)
		clean(rows)
		return rows[0].(map[string]any)
	}
	review := func() string { return fmt.Sprintf("%s/%d", queue, id(latest()["id"])) }
	first := review()
	call(s.alice.cookie, "GET", first+"/package", nil, 404)
	decision := map[string]any{"state": "approved", "message": "Private feedback"}
	call(s.bob.cookie, "POST", first, decision, 403)
	call(s.alice.cookie, "POST", first, decision, 400)
	if s.auditCount("gallery_reviewed") != 0 {
		t.Fatal("refusal audited")
	}
	decision["state"] = "refused"
	call(s.alice.cookie, "POST", first, decision, 204)
	call(s.alice.cookie, "POST", first, decision, 404)
	call(s.alice.cookie, "GET", first+"/package", nil, 404)
	rows := call(s.bob.cookie, "GET", queue, nil, 200)["reviews"].([]any)
	refused := rows[0].(map[string]any)
	if refused["message"] != "Private feedback" || refused["state"] != "refused" {
		t.Fatal(refused)
	}
	author := call(s.bob.cookie, "GET", preview, nil, 200)
	p := author["package"].(map[string]any)
	if p["version"] != float64(2) || p["id"] != out["package"].(map[string]any)["id"] {
		t.Fatal(author)
	}
	req["revision"] = author["revision"]
	call(s.bob.cookie, "POST", preview, req, 204)
	next := review()
	decision["state"] = "approved"
	decision["checked"] = true
	call(s.alice.cookie, "POST", next, decision, 204)
	if s.auditCount("gallery_reviewed") != 2 {
		t.Fatal("audit missing")
	}
	notices := call(s.bob.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil, 200)["notifications"].([]any)
	if len(notices) < 2 || strings.Contains(fmt.Sprint(notices), "Private feedback") {
		t.Fatal(notices)
	}
	for i, n := range notices[:2] {
		item := n.(map[string]any)
		if item["kind"] != "gallery_reviewed" || item["params"].(map[string]any)["decision"] != []string{"approved", "refused"}[i] || item["target"].(map[string]any)["item"] != "skills" {
			t.Fatal(item)
		}
	}
	if s.scalar("SELECT count(*) FROM gallery_skills") != 0 || feed.catalogFetches() != 0 {
		t.Fatal("published without signature")
	}
	call(s.bob.cookie, "GET", next+"/package", nil, 403)
	rec := s.request(http.MethodGet, next+"/package", nil, sameOrigin(s.alice.cookie))
	z, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, entry := range z.File {
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		clean(string(data))
		if strings.Contains(string(data), "feedback") {
			t.Fatal("feedback in release")
		}
		files[entry.Name] = data
	}
	if len(files) != 2 || string(files["entry.json"]) != p["entry"] {
		t.Fatal("package differs from preview")
	}
	now := time.Now().UTC()
	raw, err := json.Marshal(map[string]any{"format": 2, "sequence": 1, "published_at": now.Add(-time.Hour).Format(time.RFC3339), "expires_at": now.Add(time.Hour).Format(time.RFC3339), "apps": []any{}, "skills": []json.RawMessage{files["entry.json"]}})
	if err != nil {
		t.Fatal(err)
	}
	feed.mu.Lock()
	feed.files = files
	feed.files["catalog.json"] = raw
	feed.files["catalog.json.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(feed.priv, raw)))
	feed.mu.Unlock()
	call(s.alice.cookie, "POST", galleryPath(s.one)+"/refresh", map[string]any{}, 200)
	install := fmt.Sprintf("/api/workspaces/%d/skill-gallery/%s/install", s.one, p["id"])
	got := call(s.carol.cookie, "POST", install, map[string]any{"scope": "user"}, 201)
	if got["body"] != p["body"] || got["origin"] != fmt.Sprintf("gallery:%s@2", p["id"]) {
		t.Fatal(got)
	}
	if s.scalar("SELECT count(*) FROM skills WHERE id=? AND body=?", id(sk["id"]), input["body"]) != 1 {
		t.Fatal("source changed")
	}
}

func TestSkillReviewCannotApproveOwnOrAnotherKind(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key })
	for i, kind := range []string{"skill", "app"} {
		user := s.alice.id
		if kind == "app" {
			user = s.bob.id
		}
		s.exec("INSERT INTO gallery_reviews(workspace_id,author,kind,source_id,version,package) VALUES(?,?,?,1,1,'{}')", s.one, user, kind)
		route := fmt.Sprintf("/api/workspaces/%d/skill-reviews/%d", s.one, i+1)
		s.refused(s.alice.cookie, "POST", route, map[string]any{"state": "approved", "message": "ok", "checked": true}, 404, "skill_not_found")
	}
	if s.auditCount("gallery_reviewed") != 0 || s.scalar("SELECT count(*) FROM notifications WHERE kind='gallery_reviewed'") != 0 {
		t.Fatal("refused actions had side effects")
	}
}
