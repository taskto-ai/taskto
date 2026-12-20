package server

import (
	"net/http"
	"testing"
)

func (s *stack) sessionEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'session_policy_changed'`)
}

func (s *stack) sessionRows() int64 { return s.scalar(`SELECT count(*) FROM sessions`) }

func TestASessionPolicyLoweringEndsTheOlderSessionsOnlyWithTheReceiptOfItsPreview(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	s.exec(`UPDATE sessions SET created_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '-3 hours'), expires_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+20 days')
		WHERE user_id = ?`, s.bob.id)
	lower := changes("session_lifetime", "120")
	rows, sessions := s.settingRows(), s.sessionRows()

	code, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, preview)
	}
	removals, _ := preview["removals"].([]any)
	if len(removals) != 1 || removals[0].(map[string]any)["unit"] != "sessions" || removals[0].(map[string]any)["count"] != float64(1) {
		t.Fatalf("the preview: %v", preview)
	}
	receipts := receiptsFrom(t, preview)
	code, body := s.patchSettings(s.alice.cookie, s.one, lower)
	if code != http.StatusConflict || body["code"] != "server_setting_confirmation_required" {
		t.Fatalf("a lowering without a receipt: %d %v", code, body)
	}
	if s.settingRows() != rows || s.sessionEvents() != 0 || s.sessionRows() != sessions {
		t.Fatal("a refused lowering wrote")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK {
		t.Fatalf("the old session was refused before the policy was saved: %d", code)
	}

	if code, saved := s.patchSettings(s.alice.cookie, s.one, withReceipts(lower, receipts)); code != http.StatusOK {
		t.Fatalf("%d %v", code, saved)
	}
	if s.sessionEvents() != 1 || s.settingEvents() != 0 || s.sessionRows() != sessions-1 {
		t.Fatalf("%d events, %d generic events, %d sessions of %d", s.sessionEvents(), s.settingEvents(), s.sessionRows(), sessions)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("the session older than the new lifetime got %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK {
		t.Fatalf("a fresh session got %d", code)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("session_lifetime", "43200")); code != http.StatusOK {
		t.Fatalf("raising needs no receipt: %d %v", code, body)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("raising the lifetime brought an ended session back: %d", code)
	}
}

func TestTheOneWhoIsNotTheOperatorCannotChangeTheSessionPolicy(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	lower := changes("session_lifetime", "120", "session_idle_timeout", "30")
	_, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	body := withReceipts(lower, receiptsFrom(t, preview))
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	rows, sessions := s.settingRows(), s.sessionRows()
	for name, tt := range map[string]struct {
		do   func() (int, map[string]any)
		code int
	}{
		"an admin of a workspace they made": {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, bobs, body) }, http.StatusForbidden},
		"a member of the setup workspace":   {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.one, body) }, http.StatusForbidden},
		"an outsider of a workspace":        {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.two, body) }, http.StatusNotFound},
		"nobody logged in":                  {func() (int, map[string]any) { return s.patchSettings("", s.one, body) }, http.StatusUnauthorized},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodPatch, settingsPath(s.one), body)
		}, http.StatusForbidden},
	} {
		if code, got := tt.do(); code != tt.code || got["settings"] != nil {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if s.settingRows() != rows || s.sessionEvents() != 0 || s.sessionRows() != sessions {
		t.Fatal("a refused request wrote")
	}
}
