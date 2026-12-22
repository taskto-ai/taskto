package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
	body := map[string]any{"min_group_size": 9, "version": 0}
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
	body := map[string]any{"min_group_size": 9, "version": 0}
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
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || got["min_group_size"] != float64(5) || len(got) != 2 || got["version"] != float64(0) {
		t.Fatalf("defaults = %d %v", rec.Code, got)
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 {
		t.Fatal("a read wrote a row")
	}

	code, saved := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "version": 0})
	if code != http.StatusOK || saved["min_group_size"] != float64(9) || len(saved) != 2 || saved["version"] != float64(1) {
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
	if held := decodedDetails(t, details); len(held) != 1 || held["min_group_size"] != float64(9) {
		t.Fatalf("the audit row holds more than the size: %s", details)
	}

	code, same := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "version": 1})
	if code != http.StatusOK || same["version"] != float64(1) || s.adoptionAudits() != 1 {
		t.Fatalf("unchanged put = %d %v, %d events", code, same, s.adoptionAudits())
	}
}

func TestAPreUpgradeFormsMinutesPerTurnIsIgnoredAndItsSizeStillSaves(t *testing.T) {
	s := newStack(t)
	code, saved := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "minutes_per_turn": 6, "version": 0})
	if code != http.StatusOK || saved["min_group_size"] != float64(9) || saved["version"] != float64(1) || len(saved) != 2 {
		t.Fatalf("put with minutes = %d %v", code, saved)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_settings_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); len(held) != 1 || held["min_group_size"] != float64(9) {
		t.Fatalf("the audit row holds more than the size: %s", details)
	}
	for _, minutes := range []any{nil, 12} {
		code, same := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 9, "minutes_per_turn": minutes, "version": 1})
		if code != http.StatusOK || same["version"] != float64(1) || len(same) != 2 || s.adoptionAudits() != 1 {
			t.Fatalf("minutes %v alone changed something: %d %v, %d events", minutes, code, same, s.adoptionAudits())
		}
	}
	s.refused(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 3, "minutes_per_turn": 6, "version": 1}, http.StatusBadRequest, "adoption_settings_invalid")
	if s.adoptionAudits() != 1 || s.scalar(`SELECT min_group_size FROM adoption_settings`) != 9 {
		t.Fatal("a refused save changed the setting or recorded an event")
	}
}

func TestTheAdoptionSettingsRefuseWhatIsBelowTheFloorOrStale(t *testing.T) {
	s := newStack(t)
	invalid := []map[string]any{
		{"min_group_size": 2, "version": 0},
		{"min_group_size": 3, "version": 0},
		{"min_group_size": 4, "version": 0},
		{"min_group_size": 1001, "version": 0},
		{"version": 0},
		{"min_group_size": 5},
	}
	for _, body := range invalid {
		s.refused(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), body, http.StatusBadRequest, "adoption_settings_invalid")
	}
	for _, body := range []map[string]any{{"min_group_size": 5.5, "version": 0}, {"min_group_size": "5", "version": 0}, {"min_group_size": 5, "version": 0, "extra": 1}, {"min_group_size": 5, "minutes_per_turn": "6", "version": 0}, {"min_group_size": 5, "minutes_per_turn": 6.5, "version": 0}} {
		s.refused(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), body, http.StatusBadRequest, "invalid_json")
	}
	if s.scalar(`SELECT count(*) FROM adoption_settings`) != 0 || s.adoptionAudits() != 0 {
		t.Fatal("a refused value left a row or an audit event")
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 7, "version": 0}); code != http.StatusOK {
		t.Fatalf("first save = %d", code)
	}
	code, stale := s.browser(s.alice.cookie, http.MethodPut, s.adoptionPath(s.one), map[string]any{"min_group_size": 8, "version": 0})
	current, _ := stale["current"].(map[string]any)
	if code != http.StatusConflict || stale["code"] != "adoption_settings_changed" || current["min_group_size"] != float64(7) || current["version"] != float64(1) {
		t.Fatalf("stale = %d %v", code, stale)
	}
	if s.adoptionAudits() != 1 || s.scalar(`SELECT min_group_size FROM adoption_settings`) != 7 {
		t.Fatal("a stale save changed the settings or recorded an event")
	}
}

func (s *stack) adoptionReportPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/adoption/report", ws)
}

func (s *stack) adoptionViews() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_viewed'`)
}

func daysAgo(n int) string {
	return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02")
}

func TestOnlyAnAdminSessionOpensTheAdoptionReportAndARefusalRecordsNothing(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	s.refused(s.bob.cookie, http.MethodPost, s.adoptionReportPath(s.one), map[string]any{}, http.StatusForbidden, "admin_only")
	s.refused("", http.MethodPost, s.adoptionReportPath(s.one), map[string]any{}, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodPost, s.adoptionReportPath(s.two), map[string]any{}, http.StatusNotFound, "workspace_not_found")
	if code, reply := s.api(token, http.MethodPost, s.adoptionReportPath(s.one), map[string]any{}); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token reached the report: %d %v", code, reply)
	}
	if s.adoptionViews() != 0 {
		t.Fatal("a refused request recorded an event")
	}
}

func TestTheAdminOfAnotherWorkspaceOnlyCannotOpenTheAdoptionReport(t *testing.T) {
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
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.two, id(decode(rec)["user"].(map[string]any)["id"]))
	s.refused(rae, http.MethodPost, s.adoptionReportPath(s.one), map[string]any{}, http.StatusNotFound, "workspace_not_found")
	if s.adoptionViews() != 0 {
		t.Fatal("a refused request recorded an event")
	}
	if code, own := s.browser(rae, http.MethodPost, s.adoptionReportPath(s.two), map[string]any{}); code != http.StatusOK || own["suppressed"] != true {
		t.Fatalf("their own workspace = %d %v", code, own)
	}
	if s.adoptionViews() != 1 || s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_viewed' AND workspace_id = ?`, s.two) != 1 {
		t.Fatal("the view was not recorded in their workspace's log")
	}
}

func TestAnAdminOpensTheAdoptionReportAndEachViewIsOneEventWithNoFigure(t *testing.T) {
	s := newStack(t)
	rec := s.request(http.MethodPost, s.adoptionReportPath(s.one), map[string]any{}, sameOrigin(s.alice.cookie))
	got := decode(rec)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || got["from"] != daysAgo(29) || got["to"] != daysAgo(0) ||
		got["min_group"] != float64(5) || got["suppressed"] != true || got["workspace"] != nil {
		t.Fatalf("default = %d %v", rec.Code, got)
	}
	if groups, ok := got["groups"].([]any); !ok || len(groups) != 0 {
		t.Fatalf("groups = %v", got["groups"])
	}
	if s.adoptionViews() != 1 {
		t.Fatalf("%d events, want one", s.adoptionViews())
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_report_viewed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); len(held) != 1 || held["days"] != float64(30) {
		t.Fatalf("the audit row holds more than the length of the range: %s", details)
	}
	from, to := daysAgo(9), daysAgo(0)
	if code, body := s.browser(s.alice.cookie, http.MethodPost, s.adoptionReportPath(s.one), map[string]any{"from": from, "to": to}); code != http.StatusOK || body["from"] != from || body["to"] != to {
		t.Fatalf("range = %d %v", code, body)
	}
	if s.adoptionViews() != 2 {
		t.Fatalf("%d events, want two", s.adoptionViews())
	}
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_report_viewed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || details != `{"days":10}` || strings.Contains(details, from) {
		t.Fatalf("details = %s, %v", details, err)
	}
}

func TestTheAdoptionReportRefusesARangeOutsideTheLimitsAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	bad := []map[string]any{
		{"from": daysAgo(92), "to": daysAgo(0)},
		{"from": daysAgo(401), "to": daysAgo(400)},
		{"from": daysAgo(1), "to": daysAgo(2)},
		{"from": "yesterday", "to": daysAgo(0)},
		{"from": ""},
		{"to": "2026-12-21 10:00"},
	}
	for _, body := range bad {
		code, reply := s.browser(s.alice.cookie, http.MethodPost, s.adoptionReportPath(s.one), body)
		params, _ := reply["params"].(map[string]any)
		if code != http.StatusBadRequest || reply["code"] != "adoption_range" || params["max"] != float64(92) || params["retention"] != float64(400) {
			t.Errorf("%v = %d %v", body, code, reply)
		}
	}
	for _, body := range []map[string]any{{"from": 5}, {"extra": 1}} {
		s.refused(s.alice.cookie, http.MethodPost, s.adoptionReportPath(s.one), body, http.StatusBadRequest, "invalid_json")
	}
	if s.adoptionViews() != 0 {
		t.Fatal("a refused range recorded an event")
	}
	for _, body := range []map[string]any{{"from": daysAgo(91), "to": daysAgo(0)}, {"from": daysAgo(400), "to": daysAgo(400)}} {
		if code, reply := s.browser(s.alice.cookie, http.MethodPost, s.adoptionReportPath(s.one), body); code != http.StatusOK {
			t.Errorf("%v = %d %v", body, code, reply)
		}
	}
	if s.adoptionViews() != 2 {
		t.Fatalf("%d events, want two", s.adoptionViews())
	}
}

func TestAReadOfTheAdoptionReportIsRefusedAsAGetAndWritesNothing(t *testing.T) {
	s := newStack(t)
	rec := s.request(http.MethodGet, s.adoptionReportPath(s.one), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusNotFound || s.adoptionViews() != 0 {
		t.Fatalf("GET = %d, %d events", rec.Code, s.adoptionViews())
	}
}

func TestAnEmptyBodyOpensTheAdoptionReportWithTheDefaultRange(t *testing.T) {
	s := newStack(t)
	asJSON := func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }
	for _, body := range []string{"", " \n"} {
		req := httptest.NewRequest(http.MethodPost, s.adoptionReportPath(s.one), strings.NewReader(body))
		sameOrigin(s.alice.cookie)(req)
		asJSON(req)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		got := decode(rec)
		if rec.Code != http.StatusOK || got["from"] != daysAgo(29) || got["to"] != daysAgo(0) {
			t.Fatalf("empty body %q = %d %s", body, rec.Code, rec.Body)
		}
	}
	if s.adoptionViews() != 2 {
		t.Fatalf("%d events, want two", s.adoptionViews())
	}
	req := httptest.NewRequest(http.MethodPost, s.adoptionReportPath(s.one), strings.NewReader("{"))
	sameOrigin(s.alice.cookie)(req)
	asJSON(req)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" || s.adoptionViews() != 2 {
		t.Fatalf("broken body = %d %s", rec.Code, rec.Body)
	}
}
