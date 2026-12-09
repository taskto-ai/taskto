package server

import (
	"fmt"
	"net/http"
	"testing"
)

func TestDeletedDocumentsAccess(t *testing.T) {
	s := newStack(t)
	s.put(s.carol.cookie, s.one, s.secret, "deleted.md", "text")
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.secret)
	if code, body := s.browser(s.carol.cookie, http.MethodDelete, base+"/docs/deleted.md", map[string]any{}); code != http.StatusOK {
		t.Fatalf("delete: %d %v", code, body)
	}
	code, body := s.browser(s.carol.cookie, http.MethodGet, base+"/deleted-documents", nil)
	if code != http.StatusOK || len(body["documents"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, body)
	}
	commit := body["documents"].([]any)[0].(map[string]any)["commit"]
	s.put(s.carol.cookie, s.one, s.secret, "deleted.md", "replacement")
	if code, body := s.browser(s.carol.cookie, http.MethodPost, base+"/restore/deleted.md", map[string]any{"commit": commit, "if_absent": true}); code != http.StatusConflict {
		t.Fatalf("occupied restore: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, base+"/deleted-documents", nil); code != http.StatusNotFound {
		t.Fatalf("nonmember: %d %v", code, body)
	}
}
