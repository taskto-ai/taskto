package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) adoptionExportPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/adoption/report/export", ws)
}

func (s *stack) adoptionExports() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_exported'`)
}

func TestOnlyAnAdminSessionExportsTheAdoptionReportAndARefusalRecordsNothing(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	body := map[string]any{"format": "csv"}
	s.refused(s.bob.cookie, http.MethodPost, s.adoptionExportPath(s.one), body, http.StatusForbidden, "admin_only")
	s.refused("", http.MethodPost, s.adoptionExportPath(s.one), body, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodPost, s.adoptionExportPath(s.two), body, http.StatusNotFound, "workspace_not_found")
	if code, reply := s.api(token, http.MethodPost, s.adoptionExportPath(s.one), body); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token reached the export: %d %v", code, reply)
	}
	if s.adoptionExports() != 0 || s.adoptionViews() != 0 {
		t.Fatal("a refused request recorded an event")
	}
}

func TestTheAdminOfAnotherWorkspaceOnlyCannotExportTheAdoptionReport(t *testing.T) {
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
	s.refused(rae, http.MethodPost, s.adoptionExportPath(s.one), map[string]any{"format": "json"}, http.StatusNotFound, "workspace_not_found")
	if s.adoptionExports() != 0 {
		t.Fatal("a refused request recorded an event")
	}
	own := s.request(http.MethodPost, s.adoptionExportPath(s.two), map[string]any{"format": "json"}, sameOrigin(rae))
	if own.Code != http.StatusOK || s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_report_exported' AND workspace_id = ?`, s.two) != 1 {
		t.Fatalf("their own workspace = %d %s", own.Code, own.Body)
	}
}

func TestAnAdminDownloadsTheAdoptionReportAsJSONOrCSVWithANameThatHoldsNoGroupOrWorkspace(t *testing.T) {
	s := newStack(t)
	s.exec(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Secret Team')`, s.one)
	from, to := daysAgo(9), daysAgo(0)
	for format, kind := range map[string]string{"json": "application/json", "csv": "text/csv; charset=utf-8"} {
		rec := s.request(http.MethodPost, s.adoptionExportPath(s.one), map[string]any{"format": format, "from": from, "to": to}, sameOrigin(s.alice.cookie))
		disposition := rec.Header().Get("Content-Disposition")
		want := fmt.Sprintf(`attachment; filename=adoption-report-%s_%s.%s`, from, to, format)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != kind || disposition != want ||
			rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s = %d %v", format, rec.Code, rec.Header())
		}
		for _, name := range []string{"Secret", "Home", "alice"} {
			if strings.Contains(strings.ToLower(disposition), strings.ToLower(name)) {
				t.Fatalf("the file name holds %q: %s", name, disposition)
			}
		}
		if strings.Contains(rec.Body.String(), "Secret Team") || !strings.Contains(rec.Body.String(), "suppressed") {
			t.Fatalf("%s body = %s", format, rec.Body)
		}
	}
	if s.adoptionExports() != 2 || s.adoptionViews() != 0 {
		t.Fatalf("%d exports, %d views", s.adoptionExports(), s.adoptionViews())
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_report_exported' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); len(held) != 2 || held["days"] != float64(10) || (held["format"] != "csv" && held["format"] != "json") || strings.Contains(details, from) {
		t.Fatalf("the audit row holds more than the format and the days: %s", details)
	}
}

func TestTheAdoptionExportRefusesABadFormatOrRangeAndAGetAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	for _, body := range []map[string]any{{}, {"format": "xml"}, {"format": "CSV"}, {"format": nil}, {"format": ""}} {
		s.refused(s.alice.cookie, http.MethodPost, s.adoptionExportPath(s.one), body, http.StatusBadRequest, "adoption_export_format")
	}
	s.refused(s.alice.cookie, http.MethodPost, s.adoptionExportPath(s.one), map[string]any{"format": "csv", "from": daysAgo(92), "to": daysAgo(0)}, http.StatusBadRequest, "adoption_range")
	s.refused(s.alice.cookie, http.MethodPost, s.adoptionExportPath(s.one), map[string]any{"format": 5}, http.StatusBadRequest, "invalid_json")
	s.refused(s.alice.cookie, http.MethodPost, s.adoptionExportPath(s.one), map[string]any{"format": "csv", "extra": 1}, http.StatusBadRequest, "invalid_json")
	if rec := s.request(http.MethodGet, s.adoptionExportPath(s.one), nil, sameOrigin(s.alice.cookie)); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d", rec.Code)
	}
	if s.adoptionExports() != 0 {
		t.Fatal("a refused request recorded an event")
	}
}
