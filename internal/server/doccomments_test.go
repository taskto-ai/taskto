package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/doccomments"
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
