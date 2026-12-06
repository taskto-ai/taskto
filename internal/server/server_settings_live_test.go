package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/serversettings"
)

func TestASavedWorkspaceCreationModeDecidesTheNextCreationOnTheRunningServer(t *testing.T) {
	s, _ := settingsStackBound(t, nil, func([]serversettings.Descriptor) {}, true)
	create := func(name string) int {
		code, _ := s.browser(s.bob.cookie, http.MethodPost, "/api/workspaces", map[string]string{"name": name})
		return code
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("workspace_creation", "off")); code != http.StatusOK {
		t.Fatalf("saving off: %d %v", code, body)
	}
	if code := create("Refused"); code != http.StatusForbidden {
		t.Fatalf("a creation right after saving off: %d", code)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("workspace_creation", "anyone")); code != http.StatusOK {
		t.Fatalf("saving anyone: %d %v", code, body)
	}
	if code := create("Allowed"); code != http.StatusCreated {
		t.Fatalf("a creation right after saving anyone: %d", code)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("workspace_creation", nil)); code != http.StatusOK {
		t.Fatalf("clearing: %d %v", code, body)
	}
	if code, body := s.browser(s.carol.cookie, http.MethodPost, "/api/workspaces", map[string]string{"name": "Carol's"}); code != http.StatusForbidden {
		t.Fatalf("a member, after the mode went back to its default: %d %v", code, body)
	}
}

func TestASavedQuotaIsTheOneTheRunningServerReports(t *testing.T) {
	s, _ := settingsStackFrom(t, nil, func([]serversettings.Descriptor) {})
	limit := func() float64 {
		code, body := s.browser(s.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/usage/me", s.one), nil)
		if code != http.StatusOK {
			t.Fatalf("usage: %d %v", code, body)
		}
		return body["quota"].(map[string]any)["user"].(float64)
	}
	if got := limit(); got != 0 {
		t.Fatalf("limit before = %v", got)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("storage_quota_user", "1GiB")); code != http.StatusOK {
		t.Fatalf("saving: %d %v", code, body)
	}
	if got := limit(); got != 1<<30 {
		t.Fatalf("limit after saving 1GiB = %v", got)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("storage_quota_user", nil)); code != http.StatusOK {
		t.Fatalf("clearing: %d %v", code, body)
	}
	if got := limit(); got != 0 {
		t.Fatalf("limit after clearing = %v", got)
	}
}
