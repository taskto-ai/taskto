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
	if s.auditCount("gallery_skill_submitted") != 1 {
		t.Fatal("submission not audited")
	}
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
	type recorded struct {
		workspace, actor, target int64
		targetType, details      string
	}
	var events []recorded
	reviewed, err := s.db.Query(`SELECT workspace_id,actor_id,target_type,target_id,details FROM audit_events WHERE action='gallery_reviewed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for reviewed.Next() {
		var r recorded
		if err := reviewed.Scan(&r.workspace, &r.actor, &r.targetType, &r.target, &r.details); err != nil {
			t.Fatal(err)
		}
		events = append(events, r)
	}
	if err := reviewed.Close(); err != nil || len(events) != 2 {
		t.Fatal(err, events)
	}
	for i, state := range []string{"refused", "approved"} {
		var review int64
		if err := s.db.QueryRow(`SELECT id FROM gallery_reviews WHERE kind='skill' AND version=? AND state=?`, i+1, state).Scan(&review); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"decision":%q,"submission":%d}`, state, review)
		r := events[i]
		if r.workspace != s.one || r.actor != s.alice.id || r.targetType != "workspace" || r.target != s.one || r.details != want {
			t.Fatalf("audit %d: %+v, want details %s", i, r, want)
		}
	}
	if s.scalar(`SELECT count(*) FROM audit_events WHERE details LIKE '%Private feedback%'`) != 0 {
		t.Fatal("feedback in the audit log")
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

func skillReviewStack(t *testing.T) *stack {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newStackWith(t, func(o *Options) { o.Auth.Key = key })
}

func (s *stack) skillPreview(cookie, base string) map[string]any {
	s.t.Helper()
	code, out := s.browser(cookie, "GET", base+"/submission", nil)
	if code != 200 {
		s.t.Fatalf("preview = %d %v", code, out)
	}
	return out
}

func TestSkillSubmissionOfAnotherUsersSkillIsRefusedAndRecordsNothing(t *testing.T) {
	s := skillReviewStack(t)
	mine := s.mySkills(s.one, "")
	sk := s.makeSkill(s.bob.cookie, mine, "closing")
	base := fmt.Sprintf("%s/%d", mine, sk)
	revision := s.skillPreview(s.bob.cookie, base)["revision"]
	body := map[string]any{"revision": revision, "confirm": true}
	unknown := fmt.Sprintf("%s/%d/submission", mine, sk+1000)
	_, want := s.browser(s.alice.cookie, "POST", unknown, body)
	status, got := s.browser(s.alice.cookie, "POST", base+"/submission", body)
	if status != 404 || got["code"] != want["code"] || got["code"] == nil {
		t.Fatalf("got %d %v, unknown skill answers %v", status, got, want)
	}
	if s.scalar("SELECT count(*) FROM gallery_reviews") != 0 || s.scalar("SELECT count(*) FROM audit_events WHERE action='gallery_skill_submitted'") != 0 {
		t.Fatal("a refused submission left a row")
	}
}

func TestSkillSubmissionSharesThePendingLimitWithAppsAndRecordsAnAuditEvent(t *testing.T) {
	s := skillReviewStack(t)
	mine := s.mySkills(s.one, "")
	sk := s.makeSkill(s.bob.cookie, mine, "closing")
	base := fmt.Sprintf("%s/%d", mine, sk)
	pending := func() int64 {
		return s.scalar("SELECT count(*) FROM gallery_reviews WHERE author=? AND state='pending'", s.bob.id)
	}
	for i, kind := range []string{"app", "app", "app", "skill", "skill"} {
		s.exec("INSERT INTO gallery_reviews(workspace_id,author,kind,source_id,version,package) VALUES(?,?,?,?,1,'{}')", s.one, s.bob.id, kind, 9000+i)
	}
	preview := s.skillPreview(s.bob.cookie, base)
	body := map[string]any{"revision": preview["revision"], "confirm": true}
	s.refused(s.bob.cookie, "POST", base+"/submission", body, 409, "gallery_reviews_full")
	s.refused(s.bob.cookie, "POST", base+"/submission", map[string]any{"revision": "stale", "confirm": true}, 409, "skill_preview_stale")
	s.refused(s.bob.cookie, "POST", base+"/submission", map[string]any{"revision": preview["revision"]}, 409, "skill_preview_stale")
	if pending() != 5 || s.auditCount("gallery_skill_submitted") != 0 {
		t.Fatal("a refused submission left a row")
	}
	s.exec("UPDATE gallery_reviews SET state='refused' WHERE source_id=9000")
	if code, out := s.browser(s.bob.cookie, "POST", base+"/submission", body); code != 204 {
		t.Fatalf("%d %v", code, out)
	}
	if pending() != 5 {
		t.Fatal("not queued")
	}
	var workspace, actor, target int64
	var targetType, details string
	err := s.db.QueryRow(`SELECT workspace_id,actor_id,target_type,target_id,details FROM audit_events WHERE action='gallery_skill_submitted'`).Scan(&workspace, &actor, &targetType, &target, &details)
	if err != nil {
		t.Fatal(err)
	}
	queued := s.scalar("SELECT id FROM gallery_reviews WHERE kind='skill' AND source_id=?", sk)
	want := fmt.Sprintf(`{"submission":%d}`, queued)
	if workspace != s.one || actor != s.bob.id || targetType != "workspace" || target != s.one || details != want {
		t.Fatalf("audit row: %d %d %s %d %s, want details %s", workspace, actor, targetType, target, details, want)
	}
}
