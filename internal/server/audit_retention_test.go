package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) auditRetentionPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/audit-retention%s", ws, tail)
}

func (s *stack) auditRetentionRows() int64 {
	return s.scalar(`SELECT count(*) FROM workspace_audit_retention`)
}

func (s *stack) auditRetentionAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'audit_retention_changed'`)
}

func (s *stack) auditRetentionBody(extra map[string]any) map[string]any {
	body := map[string]any{"keep_days": 30, "version": 0, "password": fakePassword}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func (s *stack) oldEvent(ws int64, daysAgo int) {
	s.t.Helper()
	s.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES (strftime('%Y-%m-%dT%H:%M:%fZ', 'now', ?), ?, 'logout')`,
		fmt.Sprintf("-%d days", daysAgo), ws)
}

func TestOnlyAnAdminSessionReadsPreviewsOrSetsAWorkspacesAuditRetention(t *testing.T) {
	s := holdsStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "", nil},
		{http.MethodPost, "/preview", map[string]any{"keep_days": 30}},
		{http.MethodPut, "", s.auditRetentionBody(nil)},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.auditRetentionPath(s.one, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.auditRetentionPath(s.one, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.auditRetentionPath(s.two, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.auditRetentionPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if s.auditRetentionRows() != 0 || s.auditRetentionAudits() != 0 {
		t.Fatalf("a refused request left %d rows and %d audit rows", s.auditRetentionRows(), s.auditRetentionAudits())
	}
}

func TestAWindowSetOnOneWorkspaceNeverReachesAnotherEvenForTheSameAdmin(t *testing.T) {
	s := holdsStack(t)
	s.oldEvent(s.one, 40)
	s.oldEvent(s.one, 50)
	s.oldEvent(s.two, 45)
	rec := s.request(http.MethodPost, s.auditRetentionPath(s.one, "/preview"), map[string]any{"keep_days": 30}, sameOrigin(s.alice.cookie))
	receipt, _ := decode(rec)["receipt"].(map[string]any)
	if id(receipt["count"]) != 2 {
		t.Fatalf("the preview of workspace one counted %v, want only its own two events", receipt)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"receipt": receipt})); code != http.StatusOK {
		t.Fatalf("set = %d %v", code, reply)
	}
	code, other := s.browser(s.alice.cookie, http.MethodGet, s.auditRetentionPath(s.two, ""), nil)
	if code != http.StatusOK || other["keep_days"] != nil || id(other["version"]) != 0 || id(other["effective_keep_days"]) != 365 {
		t.Fatalf("workspace two = %d %v", code, other)
	}
	if got := s.scalar(`SELECT count(*) FROM workspace_audit_retention WHERE workspace_id = ?`, s.two); got != 0 {
		t.Fatalf("workspace two has %d windows", got)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'audit_retention_changed' AND workspace_id = ?`, s.two); got != 0 {
		t.Fatalf("workspace two has %d audit events of the change", got)
	}
}

func TestAnAuditRetentionLongerThanTheServersIsRefusedAndOneThatIsNotAWholeNumberOfDaysToo(t *testing.T) {
	s := holdsStack(t)
	s.refused(s.alice.cookie, http.MethodPost, s.auditRetentionPath(s.one, "/preview"), map[string]any{"keep_days": 365}, http.StatusBadRequest, "audit_retention_not_shorter")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"keep_days": 400}), http.StatusBadRequest, "audit_retention_not_shorter")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"keep_days": 0}), http.StatusBadRequest, "audit_retention_keep")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"keep_days": 29}), http.StatusBadRequest, "audit_retention_floor")
	s.refused(s.alice.cookie, http.MethodPost, s.auditRetentionPath(s.one, "/preview"), map[string]any{"keep_days": 7}, http.StatusBadRequest, "audit_retention_floor")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"keep_days": 1.5}), http.StatusBadRequest, "invalid_json")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), s.auditRetentionBody(map[string]any{"nope": 1}), http.StatusBadRequest, "invalid_json")
	body := s.auditRetentionBody(nil)
	delete(body, "keep_days")
	s.refused(s.alice.cookie, http.MethodPut, s.auditRetentionPath(s.one, ""), body, http.StatusBadRequest, "invalid_json")
	if s.auditRetentionRows() != 0 || s.auditRetentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.auditRetentionRows(), s.auditRetentionAudits())
	}
}

func TestSettingAWorkspacesAuditRetentionNeedsThePasswordAgainAndTheReceiptOfThePreview(t *testing.T) {
	s := holdsStack(t)
	s.oldEvent(s.one, 40)
	s.oldEvent(s.two, 40)
	path := s.auditRetentionPath(s.one, "")
	for name, body := range map[string]map[string]any{
		"no password": s.auditRetentionBody(map[string]any{"password": nil}),
		"a wrong one": s.auditRetentionBody(map[string]any{"password": "fake-wrong-password"}),
	} {
		code, reply := s.browser(s.alice.cookie, http.MethodPut, path, body)
		if code < 400 || (reply["code"] != "current_password_required" && reply["code"] != "wrong_password") {
			t.Errorf("%s: %d %v", name, code, reply)
		}
	}
	code, reply := s.browser(s.alice.cookie, http.MethodPut, path, s.auditRetentionBody(nil))
	params, _ := reply["params"].(map[string]any)
	if code != http.StatusConflict || reply["code"] != "audit_retention_confirmation_required" || id(params["count"]) != 1 {
		t.Fatalf("without a receipt = %d %v", code, reply)
	}
	if s.auditRetentionRows() != 0 || s.auditRetentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.auditRetentionRows(), s.auditRetentionAudits())
	}

	rec := s.request(http.MethodPost, s.auditRetentionPath(s.one, "/preview"), map[string]any{"keep_days": 30}, sameOrigin(s.alice.cookie))
	preview := decode(rec)
	receipt, _ := preview["receipt"].(map[string]any)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || id(preview["keep_days"]) != 30 || id(receipt["count"]) != 1 || receipt["receipt"] == "" {
		t.Fatalf("preview = %d %v", rec.Code, preview)
	}
	if s.auditRetentionRows() != 0 || s.auditRetentionAudits() != 0 {
		t.Fatal("a preview wrote something")
	}

	code, window := s.browser(s.alice.cookie, http.MethodPut, path, s.auditRetentionBody(map[string]any{"receipt": receipt}))
	if code != http.StatusOK || id(window["keep_days"]) != 30 || id(window["version"]) != 1 || id(window["server_keep_days"]) != 365 || id(window["effective_keep_days"]) != 30 {
		t.Fatalf("set = %d %v", code, window)
	}
	by, _ := window["updated_by"].(map[string]any)
	if id(by["id"]) != s.alice.id || by["name"] != "Alice" {
		t.Fatalf("updated_by = %v", by)
	}
	code, read := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || id(read["keep_days"]) != 30 || id(read["version"]) != 1 {
		t.Fatalf("get = %d %v", code, read)
	}
	if s.auditRetentionRows() != 1 || s.auditRetentionAudits() != 1 {
		t.Fatalf("%d rows and %d audit rows, want 1 and 1", s.auditRetentionRows(), s.auditRetentionAudits())
	}
	var all string
	if err := s.db.QueryRow(`SELECT group_concat(details || action || target_type, '|') FROM audit_events WHERE action = 'audit_retention_changed'`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, `"keep_days":30`) || strings.Contains(all, "receipt") {
		t.Fatalf("audit row = %s", all)
	}

	s.refused(s.alice.cookie, http.MethodPut, path, s.auditRetentionBody(map[string]any{"keep_days": 60, "version": 0}), http.StatusConflict, "audit_retention_changed")
	code, cleared := s.browser(s.alice.cookie, http.MethodPut, path, s.auditRetentionBody(map[string]any{"keep_days": nil, "version": 1}))
	if code != http.StatusOK || cleared["keep_days"] != nil || id(cleared["version"]) != 2 || id(cleared["effective_keep_days"]) != 365 {
		t.Fatalf("clear = %d %v", code, cleared)
	}
	if s.auditRetentionAudits() != 2 {
		t.Fatalf("%d audit rows, want a change and a clear", s.auditRetentionAudits())
	}
}

func TestADisabledAdminCannotReadPreviewOrSetAWorkspacesAuditRetention(t *testing.T) {
	s := holdsStack(t)
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	for _, c := range []struct {
		method, tail string
		body         any
	}{
		{http.MethodGet, "", nil},
		{http.MethodPost, "/preview", map[string]any{"keep_days": 30}},
		{http.MethodPut, "", s.auditRetentionBody(nil)},
	} {
		if code, reply := s.browser(s.alice.cookie, c.method, s.auditRetentionPath(s.one, c.tail), c.body); code < 400 {
			t.Errorf("a disabled admin reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if s.auditRetentionRows() != 0 || s.auditRetentionAudits() != 0 {
		t.Fatal("a disabled admin changed something")
	}
}
