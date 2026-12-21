package server

import (
	"fmt"
	"net/http"
	"testing"
)

func (s *stack) adoptionPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/adoption/settings", ws)
}

func (s *stack) adoptionAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_settings_changed'`)
}

func TestOnlyAnAdminSessionReadsOrChangesTheAdoptionSettings(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	body := map[string]any{"min_group_size": 9, "minutes_per_turn": 5, "version": 0}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		var send any
		if method == http.MethodPut {
			send = body
		}
		s.refused(s.bob.cookie, method, s.adoptionPath(s.one), send, http.StatusForbidden, "admin_only")
		s.refused("", method, s.adoptionPath(s.one), send, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, method, s.adoptionPath(s.two), send, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, method, s.adoptionPath(s.one), send); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s: %d %v", method, code, reply)
		}
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 || s.adoptionAudits() != 0 {
		t.Fatalf("a refused request left a row or an audit event")
	}
}

func TestTheAdminOfAnotherWorkspaceOnlyCannotReadOrChangeTheAdoptionSettings(t *testing.T) {
	s := newStack(t)
	code, inv := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", s.two), map[string]any{"email": "rae@example.com"})
	if code != http.StatusCreated {
		t.Fatalf("invite = %d %v", code, inv)
	}
	rec := s.request(http.MethodPost, "/api/invites/accept", map[string]any{"token": inv["token"], "name": "Rae", "password": fakePassword}, sameOrigin(""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("accept = %d %s", rec.Code, rec.Body)
	}
	rae := sessionCookie(rec)
	raeID := id(decode(rec)["user"].(map[string]any)["id"])
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.two, raeID)
	if s.scalar(`SELECT count(*) FROM memberships WHERE user_id = ? AND workspace_id = ?`, raeID, s.one) != 0 {
		t.Fatal("the other workspace's admin is a member of the first")
	}
	body := map[string]any{"min_group_size": 9, "minutes_per_turn": 5, "version": 0}
	s.refused(rae, http.MethodPut, s.adoptionPath(s.one), body, http.StatusNotFound, "workspace_not_found")
	s.refused(rae, http.MethodGet, s.adoptionPath(s.one), nil, http.StatusNotFound, "workspace_not_found")
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 || s.adoptionAudits() != 0 {
		t.Fatal("a refused request left a row or an audit event")
	}
	if code, own := s.browser(rae, http.MethodPut, s.adoptionPath(s.two), body); code != http.StatusOK || own["version"] != float64(1) {
		t.Fatalf("their own workspace = %d %v", code, own)
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings WHERE workspace_id = ?`, s.one) != 0 {
		t.Fatal("the first workspace gained a row")
	}
}

func TestAnAdminReadsAndChangesTheirOwnWorkspacesAdoptionSettingsOnly(t *testing.T) {
	s := newStack(t)
	rec := s.request(http.MethodGet, s.adoptionPath(s.one), nil, sameOrigin(s.alice.cookie))
	got := decode(rec)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || got["min_group_size"] != float64(5) || got["minutes_per_turn"] != nil || got["version"] != float64(0) {
		t.Fatalf("defaults = %d %v", rec.Code, got)
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 {
		t.Fatal("a read wrote a row")
	}

	code, saved := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "minutes_per_turn": 12, "version": 0})
	if code != http.StatusOK || saved["min_group_size"] != float64(9) || saved["minutes_per_turn"] != float64(12) || saved["version"] != float64(1) {
		t.Fatalf("put = %d %v", code, saved)
	}
	if _, other := s.browser(s.alice.cookie, http.MethodGet, s.adoptionPath(s.two), nil); other["min_group_size"] != float64(5) || other["version"] != float64(0) {
		t.Fatalf("workspace two reads workspace one's settings: %v", other)
	}
	if s.adoptionAudits() != 1 {
		t.Fatalf("%d audit events, want one", s.adoptionAudits())
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_settings_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); len(held) != 2 || held["min_group_size"] != float64(9) || held["minutes_per_turn_set"] != true || holdsValue(held, "12") {
		t.Fatalf("the audit row holds more than the size and the flag: %s", details)
	}

	code, same := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "minutes_per_turn": 12, "version": 1})
	if code != http.StatusOK || same["version"] != float64(1) || s.adoptionAudits() != 1 {
		t.Fatalf("unchanged put = %d %v, %d events", code, same, s.adoptionAudits())
	}
}

func TestTheAdoptionSettingsRefuseWhatIsBelowTheFloorOrStale(t *testing.T) {
	s := newStack(t)
	invalid := []map[string]any{
		{"min_group_size": 2, "minutes_per_turn": nil, "version": 0},
		{"min_group_size": 1001, "minutes_per_turn": nil, "version": 0},
		{"min_group_size": 5, "minutes_per_turn": 0, "version": 0},
		{"min_group_size": 5, "minutes_per_turn": 241, "version": 0},
		{"minutes_per_turn": 5, "version": 0},
		{"min_group_size": 5},
	}
	for _, body := range invalid {
		s.refused(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), body, http.StatusBadRequest, "adoption_settings_invalid")
	}
	for _, body := range []map[string]any{{"min_group_size": 5.5, "version": 0}, {"min_group_size": "5", "version": 0}, {"min_group_size": 5, "version": 0, "extra": 1}} {
		s.refused(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), body, http.StatusBadRequest, "invalid_json")
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 || s.adoptionAudits() != 0 {
		t.Fatal("a refused value left a row or an audit event")
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 7, "minutes_per_turn": nil, "version": 0}); code != http.StatusOK {
		t.Fatalf("first save = %d", code)
	}
	code, stale := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 4, "minutes_per_turn": 3, "version": 0})
	current, _ := stale["current"].(map[string]any)
	if code != http.StatusConflict || stale["code"] != "adoption_settings_changed" || current["min_group_size"] != float64(7) || current["version"] != float64(1) {
		t.Fatalf("stale = %d %v", code, stale)
	}
	if s.adoptionAudits() != 1 || s.scalar(`SELECT min_group_size FROM adoption_settings`) != 7 {
		t.Fatal("a stale save changed the settings or recorded an event")
	}
}
