package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) retentionPath(ws, space int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/retention%s", ws, space, tail)
}

func (s *stack) retentionRows() int64 { return s.scalar(`SELECT count(*) FROM space_retention`) }

func (s *stack) retentionAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_retention_changed'`)
}

func (s *stack) retentionBody(extra map[string]any) map[string]any {
	body := map[string]any{
		"space_generation": s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team),
		"keep_days":        30, "version": 0, "password": fakePassword,
	}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func (s *stack) deletedRecord(space int64, daysAgo int) {
	s.t.Helper()
	collection := s.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
		SELECT id, generation, 'notes', 1, '{}' FROM spaces WHERE id = ? RETURNING id`, space)
	s.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now', ?))`,
		collection, fmt.Sprintf("-%d days", daysAgo))
}

func TestOnlyAnAdminSessionReadsPreviewsOrSetsASpacesRetention(t *testing.T) {
	s := holdsStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "", nil},
		{http.MethodPost, "/preview", map[string]any{"space_generation": 1, "keep_days": 30}},
		{http.MethodPut, "", s.retentionBody(nil)},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.retentionPath(s.one, s.team, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.retentionPath(s.one, s.team, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.retentionPath(s.two, s.team, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.retentionPath(s.one, s.team, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatalf("a refused request left %d rows and %d audit rows", s.retentionRows(), s.retentionAudits())
	}
}

func TestASpacesRetentionIsRefusedForAPrivateSpaceAnotherWorkspacesSpaceAndAStaleGeneration(t *testing.T) {
	s := holdsStack(t)
	foreign := s.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Elsewhere') RETURNING id`, s.two)
	for _, space := range []int64{s.bob.private, s.alice.private, foreign, 99999} {
		s.refused(s.alice.cookie, http.MethodGet, s.retentionPath(s.one, space, ""), nil, http.StatusNotFound, "space_not_found")
		s.refused(s.alice.cookie, http.MethodPost, s.retentionPath(s.one, space, "/preview"), map[string]any{"space_generation": 1, "keep_days": 30}, http.StatusNotFound, "space_not_found")
		s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, space, ""), s.retentionBody(nil), http.StatusNotFound, "space_not_found")
	}
	s.refused(s.alice.cookie, http.MethodGet, s.retentionPath(s.one, 0, ""), nil, http.StatusNotFound, "space_not_found")
	stale := s.retentionBody(nil)
	stale["space_generation"] = s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team) + 1
	s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, s.team, ""), stale, http.StatusConflict, "space_retention_space_changed")
	s.refused(s.alice.cookie, http.MethodPost, s.retentionPath(s.one, s.team, "/preview"), map[string]any{"space_generation": stale["space_generation"], "keep_days": 30}, http.StatusConflict, "space_retention_space_changed")
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.retentionRows(), s.retentionAudits())
	}
}

func TestAWindowLongerThanTheServersIsRefusedAndOneThatIsNotAWholeNumberOfDaysToo(t *testing.T) {
	s := holdsStack(t)
	s.refused(s.alice.cookie, http.MethodPost, s.retentionPath(s.one, s.team, "/preview"), map[string]any{"space_generation": s.retentionBody(nil)["space_generation"], "keep_days": 90}, http.StatusBadRequest, "space_retention_not_shorter")
	s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, s.team, ""), s.retentionBody(map[string]any{"keep_days": 365}), http.StatusBadRequest, "space_retention_not_shorter")
	s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, s.team, ""), s.retentionBody(map[string]any{"keep_days": 0}), http.StatusBadRequest, "space_retention_keep")
	s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, s.team, ""), s.retentionBody(map[string]any{"keep_days": 1.5}), http.StatusBadRequest, "invalid_json")
	s.refused(s.alice.cookie, http.MethodPut, s.retentionPath(s.one, s.team, ""), s.retentionBody(map[string]any{"nope": 1}), http.StatusBadRequest, "invalid_json")
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.retentionRows(), s.retentionAudits())
	}
}

func TestAPutWithoutKeepDaysIsRefusedAndNullClears(t *testing.T) {
	s := holdsStack(t)
	path := s.retentionPath(s.one, s.team, "")
	for _, version := range []int{0, 1} {
		body := s.retentionBody(map[string]any{"version": version})
		delete(body, "keep_days")
		s.refused(s.alice.cookie, http.MethodPut, path, body, http.StatusBadRequest, "invalid_json")
	}
	s.refused(s.alice.cookie, http.MethodPut, path, s.retentionBody(map[string]any{"keep_days": "30"}), http.StatusBadRequest, "invalid_json")
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.retentionRows(), s.retentionAudits())
	}
	code, window := s.browser(s.alice.cookie, http.MethodPut, path, s.retentionBody(map[string]any{"keep_days": nil}))
	if code != http.StatusOK || window["keep_days"] != nil || id(window["version"]) != 0 {
		t.Fatalf("clearing a window that was never set: %d %v", code, window)
	}
}

func TestSettingASpacesRetentionNeedsThePasswordAgainAndTheReceiptOfThePreview(t *testing.T) {
	s := holdsStack(t)
	s.deletedRecord(s.team, 40)
	path := s.retentionPath(s.one, s.team, "")
	for name, body := range map[string]map[string]any{
		"no password": s.retentionBody(map[string]any{"password": nil}),
		"a wrong one": s.retentionBody(map[string]any{"password": "fake-wrong-password"}),
	} {
		code, reply := s.browser(s.alice.cookie, http.MethodPut, path, body)
		if code < 400 || (reply["code"] != "current_password_required" && reply["code"] != "wrong_password") {
			t.Errorf("%s: %d %v", name, code, reply)
		}
	}
	code, reply := s.browser(s.alice.cookie, http.MethodPut, path, s.retentionBody(nil))
	params, _ := reply["params"].(map[string]any)
	if code != http.StatusConflict || reply["code"] != "space_retention_confirmation_required" || id(params["count"]) != 1 {
		t.Fatalf("without a receipt = %d %v", code, reply)
	}
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", s.retentionRows(), s.retentionAudits())
	}

	rec := s.request(http.MethodPost, s.retentionPath(s.one, s.team, "/preview"), map[string]any{"space_generation": s.retentionBody(nil)["space_generation"], "keep_days": 30}, sameOrigin(s.alice.cookie))
	preview := decode(rec)
	receipt, _ := preview["receipt"].(map[string]any)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || id(preview["keep_days"]) != 30 || id(receipt["count"]) != 1 || receipt["receipt"] == "" {
		t.Fatalf("preview = %d %v", rec.Code, preview)
	}
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatal("a preview wrote something")
	}

	code, window := s.browser(s.alice.cookie, http.MethodPut, path, s.retentionBody(map[string]any{"receipt": receipt}))
	if code != http.StatusOK || id(window["keep_days"]) != 30 || id(window["version"]) != 1 || id(window["server_keep_days"]) != 90 || id(window["effective_keep_days"]) != 30 {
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
	if s.retentionRows() != 1 || s.retentionAudits() != 1 {
		t.Fatalf("%d rows and %d audit rows, want 1 and 1", s.retentionRows(), s.retentionAudits())
	}
	var all string
	if err := s.db.QueryRow(`SELECT group_concat(details || action || target_type, '|') FROM audit_events WHERE action = 'space_retention_changed'`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, "Team") || !strings.Contains(all, `"keep_days":30`) {
		t.Fatalf("audit row = %s", all)
	}

	s.refused(s.alice.cookie, http.MethodPut, path, s.retentionBody(map[string]any{"keep_days": 60, "version": 0}), http.StatusConflict, "space_retention_changed")
	code, cleared := s.browser(s.alice.cookie, http.MethodPut, path, s.retentionBody(map[string]any{"keep_days": nil, "version": 1}))
	if code != http.StatusOK || cleared["keep_days"] != nil || id(cleared["version"]) != 2 || id(cleared["effective_keep_days"]) != 90 {
		t.Fatalf("clear = %d %v", code, cleared)
	}
	if s.retentionAudits() != 2 {
		t.Fatalf("%d audit rows, want a change and a clear", s.retentionAudits())
	}
}

func TestADisabledAdminCannotReadPreviewOrSetASpacesRetention(t *testing.T) {
	s := holdsStack(t)
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	for _, c := range []struct {
		method, tail string
		body         any
	}{
		{http.MethodGet, "", nil},
		{http.MethodPost, "/preview", map[string]any{"space_generation": 1, "keep_days": 30}},
		{http.MethodPut, "", s.retentionBody(nil)},
	} {
		if code, reply := s.browser(s.alice.cookie, c.method, s.retentionPath(s.one, s.team, c.tail), c.body); code < 400 {
			t.Errorf("a disabled admin reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if s.retentionRows() != 0 || s.retentionAudits() != 0 {
		t.Fatal("a disabled admin changed something")
	}
}
