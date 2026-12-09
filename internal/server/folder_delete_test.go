package server

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
)

func TestFolderDeletionKeepsRemovalBatchAtomicAndChecksAccess(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "folder/a.md", "published")
	s.put(s.bob.cookie, s.one, s.team, "folder/sub/b.md", "pinned")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "folder/a.md")
	_, doc := s.browser(s.bob.cookie, http.MethodGet, s.docs(s.one, s.team)+"/folder/sub/b.md", nil)
	pins := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-pins", s.one, s.team)
	pin := pins + "?" + (url.Values{"path": {"folder/sub/b.md"}, "identity": {doc["identity"].(string)}}).Encode()
	if code, body := s.browser(s.bob.cookie, http.MethodPut, pin, nil); code != http.StatusNoContent {
		t.Fatalf("pin: %d %v", code, body)
	}
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	endpoint := fmt.Sprintf("/api/workspaces/%d/spaces/%d/folder-deletion/folder", s.one, s.team)
	code, preview := s.browser(s.bob.cookie, http.MethodGet, endpoint, nil)
	if code != http.StatusOK || preview["count"] != float64(2) {
		t.Fatalf("preview: %d %v", code, preview)
	}
	request := map[string]any{"version": preview["version"]}
	if code, body := s.browser(s.carol.cookie, http.MethodPost, endpoint, request); code != http.StatusForbidden {
		t.Fatalf("viewer: %d %v", code, body)
	}
	s.exec(`CREATE TRIGGER reject_folder_removal BEFORE INSERT ON document_removals WHEN NEW.path = 'folder/sub/b.md' BEGIN SELECT RAISE(ABORT, 'test failure'); END`)
	if code, body := s.browser(s.bob.cookie, http.MethodPost, endpoint, request); code == http.StatusOK {
		t.Fatalf("failure succeeded: %d %v", code, body)
	}
	s.exec(`DROP TRIGGER reject_folder_removal`)
	if got := s.content(p.token); got != "published" {
		t.Fatalf("publication = %q", got)
	}
	if n := s.scalar(`SELECT count(*) FROM document_removals WHERE space_id=? AND path LIKE 'folder/%'`, s.team); n != 0 {
		t.Fatalf("partial removals = %d", n)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, pins, nil); code != http.StatusOK || len(body["docs"].([]any)) != 1 {
		t.Fatalf("pins after failure: %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, "folder/new.md", "new")
	if code, body := s.browser(s.bob.cookie, http.MethodPost, endpoint, request); code != http.StatusConflict {
		t.Fatalf("stale: %d %v", code, body)
	}
	code, preview = s.browser(s.bob.cookie, http.MethodGet, endpoint, nil)
	if code != http.StatusOK || preview["count"] != float64(3) {
		t.Fatalf("new preview: %d %v", code, preview)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, endpoint, map[string]any{"version": preview["version"]}); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, body)
	}
	s.gone(p.token)
	s.put(s.bob.cookie, s.one, s.team, "folder/sub/b.md", "replacement")
	if code, body := s.browser(s.bob.cookie, http.MethodGet, pins, nil); code != http.StatusOK || len(body["docs"].([]any)) != 0 {
		t.Fatalf("pins after reuse: %d %v", code, body)
	}
}
