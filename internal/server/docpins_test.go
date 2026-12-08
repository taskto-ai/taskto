package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/docpins"
)

func TestDocumentPinsRespectAccessAndIdentity(t *testing.T) {
	s := newStack(t)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "first")
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-pins", s.one, s.team)
	url := base + "?path=a.md"
	list := func(cookie string, want int) {
		t.Helper()
		code, body := s.browser(cookie, http.MethodGet, base, nil)
		if code != http.StatusOK {
			t.Fatalf("list: %d %v", code, body)
		}
		data, _ := json.Marshal(body)
		var result docpins.List
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		nonnull.Require(t, result)
		if len(result.Docs) != want {
			t.Fatalf("pins = %+v, want %d", result.Docs, want)
		}
	}
	list(s.carol.cookie, 0)
	if code, _ := s.browser(s.carol.cookie, http.MethodPut, url, nil); code != http.StatusForbidden {
		t.Fatalf("viewer pin: %d", code)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPut, url, nil); code != http.StatusNoContent {
		t.Fatalf("pin: %d %v", code, body)
	}
	list(s.carol.cookie, 1)
	if code, _ := s.browser(s.carol.cookie, http.MethodDelete, url, nil); code != http.StatusForbidden {
		t.Fatalf("viewer unpin: %d", code)
	}
	wrong := fmt.Sprintf("/api/workspaces/%d/spaces/%d/document-pins", s.two, s.team)
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, wrong, nil); code != http.StatusNotFound {
		t.Fatalf("wrong workspace: %d", code)
	}
	v := s.version(s.bob.cookie, s.one, s.team, "a.md")
	if code, body := s.browser(s.bob.cookie, http.MethodPut, s.docs(s.one, s.team)+"/a.md", map[string]any{"content": "edited", "base_version": v}); code != http.StatusOK {
		t.Fatalf("edit: %d %v", code, body)
	}
	list(s.carol.cookie, 1)
	v = s.version(s.bob.cookie, s.one, s.team, "a.md")
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/a.md?base_version="+fmt.Sprint(v), nil); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, "a.md", "replacement")
	list(s.carol.cookie, 0)
	if code, body := s.browser(s.bob.cookie, http.MethodPut, url, nil); code != http.StatusNoContent {
		t.Fatalf("repin: %d %v", code, body)
	}
	list(s.carol.cookie, 1)
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/a.md", map[string]any{"to": "b.md", "base_version": s.version(s.bob.cookie, s.one, s.team, "a.md")}); code != http.StatusOK {
		t.Fatalf("move: %d %v", code, body)
	}
	s.put(s.bob.cookie, s.one, s.team, "a.md", "another")
	list(s.carol.cookie, 0)
	if code, body := s.browser(s.bob.cookie, http.MethodPut, url, nil); code != http.StatusNoContent {
		t.Fatalf("pin again: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, url, nil); code != http.StatusNoContent {
		t.Fatalf("unpin: %d %v", code, body)
	}
	list(s.carol.cookie, 0)
	if code, _ := s.browser(s.bob.cookie, http.MethodPut, base+"?path=missing.md", nil); code != http.StatusNotFound {
		t.Fatalf("missing: %d", code)
	}
	s.exec(`DELETE FROM space_members WHERE space_id=? AND user_id=?`, s.team, s.carol.id)
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, base, nil); code != http.StatusNotFound {
		t.Fatalf("removed member: %d", code)
	}
}
