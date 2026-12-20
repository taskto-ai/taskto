package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func auditExportPath(ws int64, query string) string {
	p := fmt.Sprintf("/api/workspaces/%d/audit/export", ws)
	if query != "" {
		p += "?" + query
	}
	return p
}

func (s *stack) exportAs(with func(*http.Request), ws int64, query string) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.request(http.MethodGet, auditExportPath(ws, query), nil, with)
}

func exportedEvents(t *testing.T, rec *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d %s", rec.Code, rec.Body)
	}
	var out []map[string]any
	sc := bufio.NewScanner(rec.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e map[string]any
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("a line of the export isn't JSON: %q", sc.Text())
		}
		out = append(out, e)
	}
	return out
}

func exportedIDs(events []map[string]any) []int64 {
	var ids []int64
	for _, e := range events {
		ids = append(ids, id(e["id"]))
	}
	return ids
}

func (s *stack) exportRows(ws int64) int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action = 'audit_exported'`, ws)
}

func (s *stack) auditToken(cookie string, ws int64) string {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]any{"name": "siem", "audit_read": true})
	if code != http.StatusCreated || body["audit_read"] != true {
		s.t.Fatalf("audit token = %d %v", code, body)
	}
	return body["token"].(string)
}

func (s *stack) dave(role string) person {
	s.t.Helper()
	code, inv := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", s.two), map[string]any{"email": "dave@example.com", "role": role})
	if code != http.StatusCreated {
		s.t.Fatalf("invite = %d %v", code, inv)
	}
	rec := s.request(http.MethodPost, "/api/invites/accept", map[string]any{"token": inv["token"], "name": "Dave", "password": fakePassword}, sameOrigin(""))
	if rec.Code != http.StatusCreated {
		s.t.Fatalf("accept = %d %s", rec.Code, rec.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return person{id: id(body["user"].(map[string]any)["id"]), cookie: sessionCookie(rec)}
}

func TestAuditExportHoldsTheSameEventsAsTheLogOldestFirst(t *testing.T) {
	s := newStack(t)
	code, log := s.browser(s.alice.cookie, http.MethodGet, auditPath(s.one, "limit=200"), nil)
	if code != http.StatusOK || log["next"] != "" {
		t.Fatalf("log = %d %v", code, log)
	}
	want := log["events"].([]any)
	slices.Reverse(want)

	rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, "")
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-ndjson" {
		t.Fatalf("content type %q", ct)
	}
	got := exportedEvents(t, rec)
	if len(got) != len(want) || len(got) == 0 {
		t.Fatalf("%d events exported, the log has %d", len(got), len(want))
	}
	for i := range got {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("event %d differs:\nexport %v\nlog    %v", i, got[i], want[i])
		}
	}
	ids := exportedIDs(got)
	if !slices.IsSorted(ids) {
		t.Fatalf("not oldest first: %v", ids)
	}
	trailer := rec.Result().Trailer
	if trailer.Get("X-Audit-Last-Id") != fmt.Sprint(ids[len(ids)-1]) || trailer.Get("X-Audit-More") != "false" {
		t.Fatalf("trailers %v", trailer)
	}
}

func TestAuditExportFiltersLikeTheLogAndRefusesWhatItDoesNotTake(t *testing.T) {
	s := newStack(t)
	_, log := s.browser(s.alice.cookie, http.MethodGet, auditPath(s.one, "action=space_created&actor="+fmt.Sprint(s.alice.id)), nil)
	want := eventIDs(t, log)
	slices.Reverse(want)
	got := exportedIDs(exportedEvents(t, s.exportAs(sameOrigin(s.alice.cookie), s.one, "action=space_created&actor="+fmt.Sprint(s.alice.id))))
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("export %v, log %v", got, want)
	}

	future := exportedEvents(t, s.exportAs(sameOrigin(s.alice.cookie), s.one, "from=2999-01-01T00:00:00Z"))
	if len(future) != 0 {
		t.Fatalf("events after the year 2999: %v", future)
	}

	before := s.exportRows(s.one)
	for query, code := range map[string]string{
		"cursor=abc":                            "bad_request",
		"limit=5":                               "bad_request",
		"after=-1":                              "bad_request",
		"after=x":                               "bad_request",
		"action=nope":                           "bad_request",
		"from=0500-01-01T00:00:00Z":             "audit_time_invalid",
		"actor=0":                               "bad_request",
		"target_type=" + strings.Repeat("x", 3): "bad_request",
	} {
		rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, query)
		if rec.Code != http.StatusBadRequest || decode(rec)["code"] != code {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	if s.exportRows(s.one) != before {
		t.Fatal("a refused query recorded an export")
	}
}

func TestAuditExportResumesAfterAnEventWhileEventsArrive(t *testing.T) {
	s := newStack(t)
	first := exportedIDs(exportedEvents(t, s.exportAs(sameOrigin(s.alice.cookie), s.one, "")))
	last := first[len(first)-1]
	s.exec(`INSERT INTO audit_events (workspace_id, actor_id, action) VALUES (?, ?, 'space_created')`, s.one, s.alice.id)
	added := s.scalar(`SELECT max(id) FROM audit_events`)

	rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, fmt.Sprintf("after=%d", last))
	second := exportedIDs(exportedEvents(t, rec))
	exported := s.scalar(`SELECT min(id) FROM audit_events WHERE action = 'audit_exported' AND id > ?`, last)
	if !slices.Equal(second, []int64{exported, added}) {
		t.Fatalf("resumed %v, wanted the first export's own event %d and %d", second, exported, added)
	}
	for _, id := range second {
		if slices.Contains(first, id) {
			t.Fatalf("event %d came twice", id)
		}
	}
	if rec.Result().Trailer.Get("X-Audit-Last-Id") != fmt.Sprint(added) {
		t.Fatalf("trailers %v", rec.Result().Trailer)
	}

	empty := s.exportAs(sameOrigin(s.alice.cookie), s.one, fmt.Sprintf("after=%d", s.scalar(`SELECT max(id) FROM audit_events`)))
	if got := exportedEvents(t, empty); len(got) != 0 || empty.Result().Trailer.Get("X-Audit-Last-Id") == "" {
		t.Fatalf("past the end: %v %v", got, empty.Result().Trailer)
	}
}

func TestAuditExportIsRecordedWithCountsOnly(t *testing.T) {
	s := newStack(t)
	events := exportedEvents(t, s.exportAs(sameOrigin(s.alice.cookie), s.one, ""))
	var details string
	var actor int64
	if err := s.db.QueryRow(`SELECT details, actor_id FROM audit_events WHERE workspace_id = ? AND action = 'audit_exported'`, s.one).Scan(&details, &actor); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	if actor != s.alice.id || d["events"] != float64(len(events)) || d["more"] != false || d["via"] != "session" || len(d) != 5 {
		t.Fatalf("actor %d details %v", actor, d)
	}
	if d["first_at"] != events[0]["at"] {
		t.Fatalf("range %v, first event at %v", d, events[0]["at"])
	}
	if s.exportRows(s.two) != 0 {
		t.Fatal("the export was recorded in another workspace")
	}
}

func TestAuditExportRefusesEveryoneButAnAdminOfThatWorkspace(t *testing.T) {
	s := newStack(t)
	dave := s.dave("admin")
	plain, _ := s.newToken(s.alice.cookie, s.one, "ci")
	want := map[string]struct {
		with func(*http.Request)
		ws   int64
		code int
		err  string
	}{
		"a member":                  {sameOrigin(s.bob.cookie), s.one, http.StatusForbidden, "admin_only"},
		"no login":                  {sameOrigin(""), s.one, http.StatusUnauthorized, "not_logged_in"},
		"an admin of another":       {sameOrigin(dave.cookie), s.one, http.StatusNotFound, "workspace_not_found"},
		"an outsider":               {sameOrigin(s.bob.cookie), s.two, http.StatusNotFound, "workspace_not_found"},
		"a token without the scope": {bearer(plain), s.one, http.StatusForbidden, "audit_scope_required"},
		"a made up workspace":       {sameOrigin(s.alice.cookie), 99999, http.StatusNotFound, "workspace_not_found"},
	}
	before := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'audit_exported'`)
	for name, c := range want {
		rec := s.exportAs(c.with, c.ws, "")
		if rec.Code != c.code || decode(rec)["code"] != c.err || strings.Contains(rec.Body.String(), `"action"`) {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	if rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a disabled account: %d %s", rec.Code, rec.Body)
	}
	if after := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'audit_exported'`); after != before {
		t.Fatalf("a refused request recorded %d exports", after-before)
	}
}

func TestAuditExportOfAnotherAdminHoldsOnlyHisWorkspace(t *testing.T) {
	s := newStack(t)
	dave := s.dave("admin")
	events := exportedEvents(t, s.exportAs(sameOrigin(dave.cookie), s.two, ""))
	if len(events) == 0 {
		t.Fatal("workspace two has no events")
	}
	for _, e := range events {
		if e["workspace_id"] != float64(s.two) {
			t.Fatalf("an event of another workspace: %v", e)
		}
	}
	if s.exportRows(s.one) != 0 || s.exportRows(s.two) != 1 {
		t.Fatalf("exports recorded: one %d, two %d", s.exportRows(s.one), s.exportRows(s.two))
	}
}

func TestAnAuditReadTokenExportsItsWorkspaceAndNothingElse(t *testing.T) {
	s := newStack(t)
	token := s.auditToken(s.alice.cookie, s.one)

	rec := s.exportAs(bearer(token), s.one, "")
	events := exportedEvents(t, rec)
	if len(events) == 0 {
		t.Fatal("the token exported nothing")
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'audit_exported' AND workspace_id = ?`, s.one).Scan(&details); err != nil || !strings.Contains(details, `"via":"token"`) {
		t.Fatalf("details %q, %v", details, err)
	}

	if rec := s.exportAs(bearer(token), s.two, ""); rec.Code != http.StatusNotFound || decode(rec)["code"] != "workspace_not_found" {
		t.Fatalf("another workspace: %d %s", rec.Code, rec.Body)
	}

	elsewhere := []struct{ method, path string }{
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", s.one)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.one)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.alice.private)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/search?q=a", s.one)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/boards", s.one, s.alice.private)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs", s.one, s.alice.private)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit", s.one)},
		{http.MethodGet, fmt.Sprintf("/api/workspaces/%d/tokens", s.one)},
		{http.MethodGet, "/api/me"},
	}
	for _, c := range elsewhere {
		rec := s.request(c.method, c.path, nil, bearer(token))
		if rec.Code != http.StatusForbidden || decode(rec)["code"] != "token_refused" {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if code, ok, text := s.tool(token, "list_spaces", nil); code != http.StatusForbidden {
		t.Fatalf("the agent's tools: %d %v %s", code, ok, text)
	}
}

func TestAnAuditReadTokenStopsWorkingWithItsAdminRoleOrAccount(t *testing.T) {
	s := newStack(t)
	dave := s.dave("admin")
	token := s.auditToken(dave.cookie, s.two)
	if rec := s.exportAs(bearer(token), s.two, ""); rec.Code != http.StatusOK {
		t.Fatalf("while an admin: %d %s", rec.Code, rec.Body)
	}
	s.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, s.two, dave.id)
	if rec := s.exportAs(bearer(token), s.two, ""); rec.Code != http.StatusForbidden || decode(rec)["code"] != "admin_only" {
		t.Fatalf("demoted: %d %s", rec.Code, rec.Body)
	}
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.two, dave.id)
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, dave.id)
	if rec := s.exportAs(bearer(token), s.two, ""); rec.Code != http.StatusUnauthorized || decode(rec)["code"] != "token_invalid" {
		t.Fatalf("disabled: %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyAnAdminMakesAnAuditReadTokenAndItHoldsNoOtherScope(t *testing.T) {
	s := newStack(t)
	before := s.scalar(`SELECT count(*) FROM access_tokens`)
	code, body := s.browser(s.bob.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "siem", "audit_read": true})
	if code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Fatalf("a member: %d %v", code, body)
	}
	for name, extra := range map[string]map[string]any{
		"with conversations": {"read_conversations": true},
		"as an assistant":    {"assistant": map[string]any{"open": "ask"}},
	} {
		req := map[string]any{"name": "siem", "audit_read": true}
		for k, v := range extra {
			req[k] = v
		}
		code, body := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), req)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", name, code, body)
		}
	}
	if s.scalar(`SELECT count(*) FROM access_tokens`) != before {
		t.Fatal("a refused request made a token")
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'access_token_created'`); n != 0 {
		t.Fatalf("a refused request recorded %d token events", n)
	}

	s.auditToken(s.alice.cookie, s.one)
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'access_token_created'`).Scan(&details); err != nil || !strings.Contains(details, `"audit_read":true`) {
		t.Fatalf("details %q, %v", details, err)
	}

	tokenID := s.scalar(`SELECT id FROM access_tokens WHERE audit_read = 1`)
	var revision string
	if err := s.db.QueryRow(`SELECT scope_revision FROM access_tokens WHERE id = ?`, tokenID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	code, body = s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, tokenID),
		map[string]any{"read_conversations": true, "scope_revision": revision})
	if code != http.StatusNotFound || body["code"] != "token_not_found" {
		t.Fatalf("widening an audit token: %d %v", code, body)
	}
	if s.scalar(`SELECT read_conversations FROM access_tokens WHERE id = ?`, tokenID) != 0 {
		t.Fatal("the audit token gained a scope")
	}
}

func TestAnExportBytesHoldNoSecret(t *testing.T) {
	s := newStack(t)
	token := s.auditToken(s.alice.cookie, s.one)
	s.newToken(s.alice.cookie, s.one, "ci")
	rec := s.exportAs(bearer(token), s.one, "")
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("export = %d", rec.Code)
	}
	audittest.NoSecretsIn(t, rec.Body.Bytes(), map[string]string{
		"password": fakePassword, "setup token": s.setupToken, "audit token": token,
	})
	if bytes.Contains(rec.Body.Bytes(), []byte("token_hash")) {
		t.Fatal("a token hash is in the export")
	}
}

func TestAuditExportsAreRateLimitedPerWorkspace(t *testing.T) {
	s := newStack(t)
	dave := s.dave("admin")
	for i := range auditExportsPerHour {
		if rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, "action=nope"); rec.Code != http.StatusBadRequest {
			t.Fatalf("a bad query %d: %d", i, rec.Code)
		}
	}
	for i := range auditExportsPerHour {
		if rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, "after=99999999"); rec.Code != http.StatusOK {
			t.Fatalf("export %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	before := s.exportRows(s.one)
	rec := s.exportAs(sameOrigin(s.alice.cookie), s.one, "")
	if rec.Code != http.StatusTooManyRequests || decode(rec)["code"] != "audit_export_rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d %s", rec.Code, rec.Body)
	}
	if s.exportRows(s.one) != before {
		t.Fatal("a limited request recorded an export")
	}
	if rec := s.exportAs(sameOrigin(dave.cookie), s.two, ""); rec.Code != http.StatusOK {
		t.Fatalf("another workspace's limit: %d %s", rec.Code, rec.Body)
	}
}
