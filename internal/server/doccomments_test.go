package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/doccomments"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
)

func TestDocumentCommentsRespectAccessAndDocumentIdentity(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "review.md", "first")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments", s.one, s.team)
	url := base + "?path=review.md"
	code, body := s.browser(s.carol.cookie, http.MethodPost, url, map[string]any{"body": "A viewer's comment"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	thread := id(body["id"])
	reply := fmt.Sprintf("%s/%d/replies?path=review.md", base, thread)
	if code, body = s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": "A reply"}); code != http.StatusNoContent {
		t.Fatalf("reply: %d %v", code, body)
	}
	if code, body = s.browser(s.carol.cookie, http.MethodGet, url, nil); code != http.StatusOK || len(body["threads"].([]any)) != 1 || len(body["threads"].([]any)[0].(map[string]any)["comments"].([]any)) != 2 {
		t.Fatalf("list: %d %v", code, body)
	}
	other := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments?path=review.md", s.two, s.team)
	if code, _ = s.browser(s.carol.cookie, http.MethodGet, other, nil); code != http.StatusNotFound {
		t.Fatalf("wrong workspace: %d", code)
	}
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.carol.id)
	if code, _ = s.browser(s.carol.cookie, http.MethodGet, url, nil); code != http.StatusNotFound {
		t.Fatalf("removed member: %d", code)
	}
	ver := s.version(s.bob.cookie, s.one, s.team, "review.md")
	if code, body = s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/review.md?base_version="+fmt.Sprint(ver), nil); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, "review.md", "replacement")
	if code, body = s.browser(s.bob.cookie, http.MethodGet, url, nil); code != http.StatusOK || len(body["threads"].([]any)) != 0 {
		t.Fatalf("replacement: %d %v", code, body)
	}
	if code, _ = s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": "stale"}); code != http.StatusNotFound {
		t.Fatalf("stale reply: %d", code)
	}
}

func TestDocumentCommentResolutionAndArchive(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments", s.one, s.team)
	code, body := s.browser(s.bob.cookie, http.MethodPost, base+"?path=a.md", map[string]any{"body": "question"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	thread := fmt.Sprintf("%s/%d?path=a.md", base, id(body["id"]))
	if code, _ = s.browser(s.carol.cookie, http.MethodPatch, thread, map[string]any{"resolved": true}); code != http.StatusForbidden {
		t.Fatalf("viewer resolve: %d", code)
	}
	if code, body = s.browser(s.bob.cookie, http.MethodPatch, thread, map[string]any{"resolved": true}); code != http.StatusNoContent {
		t.Fatalf("editor resolve: %d %v", code, body)
	}
	s.exec(`UPDATE spaces SET archived_at = '2025-01-01T00:00:00Z' WHERE id = ?`, s.team)
	if code, _ = s.browser(s.carol.cookie, http.MethodPost, base+"?path=a.md", map[string]any{"body": "late"}); code != http.StatusForbidden {
		t.Fatalf("archived create: %d", code)
	}
	if code, _ = s.browser(s.carol.cookie, http.MethodGet, base+"?path=a.md", nil); code != http.StatusOK {
		t.Fatalf("archived read: %d", code)
	}
}

func TestDocumentCommentListsAreNeverNil(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	url := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments?path=a.md", s.one, s.team)
	check := func() {
		t.Helper()
		code, body := s.browser(s.bob.cookie, http.MethodGet, url, nil)
		if code != http.StatusOK {
			t.Fatalf("list: %d %v", code, body)
		}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var list doccomments.List
		if err := json.Unmarshal(data, &list); err != nil {
			t.Fatal(err)
		}
		nonnull.Require(t, list)
	}
	check()
	if code, body := s.browser(s.bob.cookie, http.MethodPost, url, map[string]any{"body": "text"}); code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	check()
}

func TestDocumentCommentMoveAndViewerAuthor(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments", s.one, s.team)
	url := base + "?path=a.md"
	code, body := s.browser(s.carol.cookie, http.MethodPost, url, map[string]any{"body": "question"})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	thread := fmt.Sprintf("%s/%d?path=a.md", base, id(body["id"]))
	if code, body = s.browser(s.carol.cookie, http.MethodPatch, thread, map[string]any{"resolved": true}); code != http.StatusNoContent {
		t.Fatalf("author resolve: %d %v", code, body)
	}
	if code, body = s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/a.md", map[string]any{"to": "b.md", "base_version": s.version(s.bob.cookie, s.one, s.team, "a.md")}); code != http.StatusOK {
		t.Fatalf("move: %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, "a.md", "new")
	for _, path := range []string{"a.md", "b.md"} {
		if code, body = s.browser(s.bob.cookie, http.MethodGet, base+"?path="+path, nil); code != http.StatusOK || len(body["threads"].([]any)) != 0 {
			t.Fatalf("%s: %d %v", path, code, body)
		}
	}
	if code, _ = s.browser(s.carol.cookie, http.MethodPatch, thread, map[string]any{"resolved": false}); code != http.StatusNotFound {
		t.Fatalf("stale resolve: %d", code)
	}
}

func TestDocumentMentionNotificationsFollowAccessAndIdentity(t *testing.T) {
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		o.Notifications, err = notifications.New(context.Background(), db, access.New(db, nil), notifications.Options{Key: key})
		if err != nil {
			t.Fatal(err)
		}
	})
	s.put(s.bob.cookie, s.one, s.team, "review.md", "text")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments", s.one, s.team)
	mention := fmt.Sprintf("@[Carol](user:%d)", s.carol.id)
	code, body := s.browser(s.bob.cookie, http.MethodPost, base+"?path=review.md", map[string]any{"body": mention + " " + mention + fmt.Sprintf(" @[Bob](user:%d)", s.bob.id)})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	thread := id(body["id"])
	inbox := fmt.Sprintf("/api/workspaces/%d/notifications", s.one)
	read := func() map[string]any {
		t.Helper()
		code, b := s.browser(s.carol.cookie, http.MethodGet, inbox, nil)
		if code != http.StatusOK {
			t.Fatalf("inbox: %d %v", code, b)
		}
		return b["notifications"].([]any)[0].(map[string]any)
	}
	item := read()
	if item["kind"] != "document_mention" || item["params"].(map[string]any)["title"] != "review.md" || item["target"].(map[string]any)["item"] != fmt.Sprintf("%d:review.md", s.team) {
		t.Fatalf("notice: %v", item)
	}
	if n := s.scalar(`SELECT count(*) FROM notifications`); n != 1 {
		t.Fatalf("dedup/self: %d", n)
	}
	reply := fmt.Sprintf("%s/%d/replies?path=review.md", base, thread)
	if code, b := s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": mention}); code != http.StatusNoContent {
		t.Fatalf("reply: %d %v", code, b)
	}
	if n := s.scalar(`SELECT count(*) FROM notifications`); n != 2 {
		t.Fatalf("reply: %d", n)
	}
	s.exec(`UPDATE document_threads SET space_generation = space_generation + 1000000 WHERE id = ?`, thread)
	if item = read(); item["kind"] != "changed" || item["params"] != nil {
		t.Fatalf("different generation: %v", item)
	}
	s.exec(`UPDATE document_threads SET space_generation = space_generation - 1000000 WHERE id = ?`, thread)
	s.exec(`CREATE TRIGGER fail_document_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'test'); END`)
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": mention}); code < 500 {
		t.Fatalf("failed notification: %d", code)
	}
	s.exec(`DROP TRIGGER fail_document_notice`)
	if n := s.scalar(`SELECT count(*) FROM document_comments`); n != 2 {
		t.Fatalf("comment survived failed notification: %d", n)
	}
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.carol.id)
	if item = read(); item["kind"] != "changed" || item["params"] != nil {
		t.Fatalf("removed: %v", item)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodPost, reply, map[string]any{"body": mention}); code != http.StatusNotFound {
		t.Fatalf("refused reply: %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": mention}); code != http.StatusNoContent {
		t.Fatalf("reply to removed member: %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM notifications`); n != 2 {
		t.Fatalf("refused or removed notification: %d", n)
	}
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	ver := s.version(s.bob.cookie, s.one, s.team, "review.md")
	if code, b := s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/review.md?base_version="+fmt.Sprint(ver), nil); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, b)
	}
	s.put(s.bob.cookie, s.one, s.team, "review.md", "replacement")
	if item = read(); item["kind"] != "changed" || item["params"] != nil {
		t.Fatalf("replacement: %v", item)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, reply, map[string]any{"body": mention}); code != http.StatusNotFound {
		t.Fatalf("stale reply: %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM notifications`); n != 2 {
		t.Fatalf("stale notification: %d", n)
	}
}

func TestDocumentCommentsAreListedWhileAWriterHoldsTheLock(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	url := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-comments?path=a.md", s.one, s.team)
	if code, body := s.browser(s.bob.cookie, http.MethodPost, url, map[string]any{"body": "question"}); code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	writer, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Rollback() })
	if code, body := s.browser(s.bob.cookie, http.MethodGet, url, nil); code != http.StatusOK || len(body["threads"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, body)
	}
}
