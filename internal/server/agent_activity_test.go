package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) agentActivityPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/agent-activity/view", ws)
}

func (s *stack) viewedEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_viewed'`)
}

func TestOnlyAWorkspaceAdminSessionReadsAgentActivity(t *testing.T) {
	s := newStack(t)
	path := s.agentActivityPath(s.one)
	for _, cookie := range []string{s.bob.cookie, s.carol.cookie} {
		s.refused(cookie, http.MethodPost, path, map[string]any{}, http.StatusForbidden, "admin_only")
	}
	s.refused("", http.MethodPost, path, map[string]any{}, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodPost, s.agentActivityPath(s.two), map[string]any{}, http.StatusNotFound, "workspace_not_found")
	s.refused(s.alice.cookie, http.MethodPost, s.agentActivityPath(99999), map[string]any{}, http.StatusNotFound, "workspace_not_found")

	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodPost, path, map[string]any{}); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token read the activity: %d %v", code, reply)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, path, nil); code == http.StatusOK {
		t.Fatalf("a GET of the view = %d", code)
	}
	if got := s.viewedEvents(); got != 0 {
		t.Fatalf("%d audit events for refused requests", got)
	}
}

func TestAnAdminSeesEachMembersActivityOfOnlyThisWorkspaceAndNoContent(t *testing.T) {
	s := newStack(t)
	s.byNameOn(s.one)
	s.byNameOn(s.two)
	day := "2026-12-17"
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, ?, 'agent', 'pi', '', '', 12, 34, 2)`, s.carol.id, s.one, day)
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, ?, 'agent', 'pi', '', '', 777, 888, 5)`, s.bob.id, s.two, day)
	s.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
		(?, ?, ?, 'tool', 'read_doc', 5), (?, ?, ?, 'denial', 'tool_class_denied', 1), (?, ?, ?, 'tool', 'read_doc', 99)`,
		s.carol.id, s.one, day, s.carol.id, s.one, day, s.bob.id, s.two, day)
	s.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
		(?, ?, ?, 'approval_unavailable', 'write', 3), (?, ?, ?, 'approval_asked', 'write', 7), (?, ?, ?, 'approval_asked', 'write', 4242),
		(?, ?, ?, 'approval_busy', 'write', 5)`,
		s.carol.id, s.one, day, s.carol.id, s.one, day, s.bob.id, s.two, day, s.carol.id, s.one, day)
	const marker = "MARKER-7f3a-never-in-a-reply"
	s.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify, paused_at, paused_reason)
		VALUES (?, ?, ?, ?, '{}', 'always', '2026-12-01T00:00:00.000Z', 'admin')`, s.one, s.carol.id, marker+" title", marker+" prompt")
	s.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9100, ?)`, s.one, s.carol.id, marker+" conversation")

	code, reply := s.browser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), map[string]any{"from": "2026-12-01", "to": "2026-12-18"})
	if code != http.StatusOK {
		t.Fatalf("status %d %v", code, reply)
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{marker, "777", "888", "99,", "4242"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the reply holds %q: %s", leak, raw)
		}
	}
	var carol map[string]any
	for _, m := range reply["members"].([]any) {
		if m.(map[string]any)["id"] == float64(s.carol.id) {
			carol = m.(map[string]any)
		}
	}
	if carol == nil {
		t.Fatalf("carol is not listed: %s", raw)
	}
	days := carol["days"].([]any)
	if len(days) != 1 {
		t.Fatalf("carol's days = %v", days)
	}
	d := days[0].(map[string]any)
	if d["turns"] != float64(2) || d["input_tokens"] != float64(12) || d["cache_read_tokens"] != nil {
		t.Fatalf("carol's day = %v", d)
	}
	if tools := d["tools"].([]any); len(tools) != 1 || tools[0].(map[string]any)["calls"] != float64(5) {
		t.Fatalf("tools = %v", tools)
	}
	if denials := d["denials"].([]any); len(denials) != 1 || denials[0].(map[string]any)["rule"] != "tool_class_denied" {
		t.Fatalf("denials = %v", denials)
	}
	approvals := d["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %v", approvals)
	}
	if a := approvals[0].(map[string]any); a["class"] != "write" || a["asked"] != float64(7) || a["unavailable"] != float64(3) || a["busy"] != float64(5) || a["allowed"] != float64(0) {
		t.Fatalf("approvals = %v", a)
	}
	if carol["pending_approvals"] != float64(0) {
		t.Fatalf("pending = %v", carol["pending_approvals"])
	}
	if routines := carol["routines"].(map[string]any); routines["paused_by_admin"] != float64(1) {
		t.Fatalf("routines = %v", routines)
	}

	code, other := s.browser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.two), map[string]any{"from": "2026-12-01", "to": "2026-12-18"})
	if code != http.StatusOK {
		t.Fatalf("an admin of the other workspace = %d %v", code, other)
	}
	otherRaw, _ := json.Marshal(other)
	for _, leak := range []string{marker, `"calls":5`, "tool_class_denied", `"input_tokens":12`, `"unavailable":3`, `"asked":7`} {
		if strings.Contains(string(otherRaw), leak) {
			t.Fatalf("the other workspace's report holds %q: %s", leak, otherRaw)
		}
	}
	before := s.viewedEvents()
	for _, body := range []map[string]any{
		{"from": "2026-01-01", "to": "2026-12-18"},
		{"from": "2026-12-18", "to": "2026-12-01"},
		{"from": "today"},
	} {
		s.refused(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), body, http.StatusBadRequest, "agent_activity_range")
	}
	s.refused(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), map[string]any{"since": "2026-12-01"}, http.StatusBadRequest, "invalid_json")
	path := s.agentActivityPath(s.one)
	s.rawRefused(s.alice.cookie, http.MethodPost, path, "{", http.StatusBadRequest, "invalid_json")
	s.rawRefused(s.alice.cookie, http.MethodPost, path, `{"from":"2026-12-01"} {}`, http.StatusBadRequest, "invalid_json")
	s.rawRefused(s.alice.cookie, http.MethodPost, path, `{"from":"`+strings.Repeat("x", 2048)+`"}`, http.StatusBadRequest, "invalid_json")
	if got := s.viewedEvents(); got != before {
		t.Fatalf("%d audit events after refused ranges, %d before", got, before)
	}
}

func TestOpeningTheAgentActivityRecordsOneEventWithTheNumberOfDaysOnly(t *testing.T) {
	s := newStack(t)
	const marker = "MARKER-3c1d-never-in-an-event"
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, '2026-12-17', 'agent', 'pi', '', '', 4321, 8765, 2)`, s.carol.id, s.one)
	s.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9100, ?)`, s.one, s.carol.id, marker)
	if got := s.viewedEvents(); got != 0 {
		t.Fatalf("%d events before any view", got)
	}
	code, reply := s.browser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), map[string]any{"from": "2026-12-01", "to": "2026-12-18"})
	if code != http.StatusOK || reply["from"] != "2026-12-01" {
		t.Fatalf("view = %d %v", code, reply)
	}
	if got := s.viewedEvents(); got != 1 {
		t.Fatalf("%d events after one view", got)
	}
	var actor, target int64
	var targetType, details string
	if err := s.db.QueryRow(`SELECT actor_id, target_type, target_id, details FROM audit_events WHERE action = 'agent_activity_viewed'`).Scan(&actor, &targetType, &target, &details); err != nil {
		t.Fatal(err)
	}
	if actor != s.alice.id || targetType != "workspace" || target != s.one || details != `{"days":18}` {
		t.Fatalf("event = actor %d, %s %d, %s", actor, targetType, target, details)
	}
	var row string
	if err := s.db.QueryRow(`SELECT json_object('d', details, 'c', client_addr, 't', target_type) FROM audit_events WHERE action = 'agent_activity_viewed'`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{marker, "4321", "8765", "Carol", "carol", "2026-12-01", "2026-12-18"} {
		if strings.Contains(row, leak) {
			t.Fatalf("the event holds %q: %s", leak, row)
		}
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), map[string]any{}); code != http.StatusOK {
		t.Fatalf("default range = %d", code)
	}
	if got := s.viewedEvents(); got != 2 {
		t.Fatalf("%d events after two views", got)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_viewed' AND details = '{"days":30}'`); got != 1 {
		t.Fatalf("the default range is not 30 days")
	}
	for _, raw := range []string{"", " \n"} {
		if code, reply := s.rawBrowser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), raw); code != http.StatusOK || reply["to"] == nil {
			t.Fatalf("an empty body %q = %d %v", raw, code, reply)
		}
	}
	if got := s.viewedEvents(); got != 4 {
		t.Fatalf("%d events after two empty-body views", got)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_viewed' AND details = '{"days":30}'`); got != 3 {
		t.Fatalf("%d default-range events after empty bodies", got)
	}
	code, list := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit", s.one), nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(list), "agent_activity_viewed") {
		t.Fatalf("the admin's audit log does not list the view: %d %v", code, list)
	}
}

func (s *stack) settingsPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/agent-activity/settings", ws)
}

func (s *stack) byNameOn(ws int64) {
	s.t.Helper()
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.settingsPath(ws), map[string]any{"by_name": true, "members_told": true}); code != http.StatusOK || reply["by_name"] != true {
		s.t.Fatalf("turning the view on = %d %v", code, reply)
	}
}

func (s *stack) byNameEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_by_name_changed'`)
}

func TestOnlyAnAdminSessionOfThisWorkspaceReadsOrTurnsTheByNameView(t *testing.T) {
	s := newStack(t)
	path := s.settingsPath(s.one)
	on := map[string]any{"by_name": true, "members_told": true}
	for _, cookie := range []string{s.bob.cookie, s.carol.cookie} {
		s.refused(cookie, http.MethodGet, path, nil, http.StatusForbidden, "admin_only")
		s.refused(cookie, http.MethodPut, path, on, http.StatusForbidden, "admin_only")
	}
	s.refused("", http.MethodPut, path, on, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodPut, s.settingsPath(s.two), on, http.StatusNotFound, "workspace_not_found")
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodPut, path, on); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token turned the view on: %d %v", code, reply)
	}
	s.refused(s.alice.cookie, http.MethodPut, path, map[string]any{"by_name": true}, http.StatusBadRequest, "agent_activity_members_not_told")
	for _, body := range []map[string]any{{}, {"by_name": nil}, {"members_told": true}} {
		s.refused(s.alice.cookie, http.MethodPut, path, body, http.StatusBadRequest, "agent_activity_by_name_missing")
	}
	s.byNameOn(s.two)
	s.refused(s.alice.cookie, http.MethodPut, s.settingsPath(s.two), map[string]any{}, http.StatusBadRequest, "agent_activity_by_name_missing")
	if got := s.byNameEvents(); got != 1 {
		t.Fatalf("%d events: an empty body changed the switch", got)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.settingsPath(s.two), map[string]any{"by_name": false}); code != http.StatusOK || reply["by_name"] != false {
		t.Fatalf("off in two = %d %v", code, reply)
	}
	s.refused(s.alice.cookie, http.MethodPut, path, map[string]any{"by_name": true, "members_told": true, "extra": 1}, http.StatusBadRequest, "invalid_json")
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_by_name_changed' AND workspace_id = ?`, s.one); got != 0 {
		t.Fatalf("%d events for refused changes", got)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || reply["by_name"] != false {
		t.Fatalf("the default = %d %v", code, reply)
	}

	s.byNameOn(s.one)
	if code, reply := s.browser(s.alice.cookie, http.MethodGet, s.settingsPath(s.two), nil); code != http.StatusOK || reply["by_name"] != false {
		t.Fatalf("turning one workspace on turned another on: %d %v", code, reply)
	}
	code, list := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit", s.one), nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(list), "agent_activity_by_name_changed") {
		t.Fatalf("the audit log does not list the change: %d %v", code, list)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, path, map[string]any{"by_name": false}); code != http.StatusOK || reply["by_name"] != false {
		t.Fatalf("off = %d %v", code, reply)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_activity_by_name_changed' AND workspace_id = ?`, s.one); got != 2 {
		t.Fatalf("%d events after on and off", got)
	}
}

func TestWhileTheByNameViewIsOffNoMemberIsNamed(t *testing.T) {
	s := newStack(t)
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, '2026-12-17', 'agent', 'pi', '', '', 12, 34, 2)`, s.carol.id, s.one)
	s.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, '2026-12-17', 'approval_asked', 'write', 7)`, s.carol.id, s.one)
	code, reply := s.browser(s.alice.cookie, http.MethodPost, s.agentActivityPath(s.one), map[string]any{"from": "2026-12-01", "to": "2026-12-18"})
	if code != http.StatusOK || reply["by_name"] != false {
		t.Fatalf("view = %d %v", code, reply)
	}
	raw, _ := json.Marshal(reply)
	for _, leak := range []string{"Carol", "Alice", "Bob", `"name"`, `"id"`} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("an off view holds %q: %s", leak, raw)
		}
	}
	if members := reply["members"].([]any); len(members) != 0 {
		t.Fatalf("members = %v", members)
	}
	days := reply["totals"].(map[string]any)["days"].([]any)
	if len(days) != 1 || !strings.Contains(fmt.Sprint(days), "asked:7") || days[0].(map[string]any)["turns"] != float64(2) {
		t.Fatalf("totals = %v", days)
	}
}

func TestAMembersOwnActivityAndNoticeAreTheirSessionsOnly(t *testing.T) {
	s := newStack(t)
	base := func(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/agent-activity", ws) }
	const days = "?from=2026-12-01&to=2026-12-18"
	s.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES
		(?, ?, '2026-12-17', 'tool', 'read_doc', 5), (?, ?, '2026-12-17', 'tool', 'write_doc', 4242), (?, ?, '2026-12-17', 'tool', 'write_doc', 777)`,
		s.carol.id, s.one, s.bob.id, s.one, s.alice.id, s.one)

	code, reply := s.browser(s.carol.cookie, http.MethodGet, base(s.one)+"/me"+days, nil)
	raw, _ := json.Marshal(reply)
	if code != http.StatusOK || reply["member"].(map[string]any)["id"] != float64(s.carol.id) || !strings.Contains(string(raw), `"calls":5`) {
		t.Fatalf("carol's own activity = %d %s", code, raw)
	}
	for _, leak := range []string{"4242", "777", "write_doc"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("carol's own activity holds %q: %s", leak, raw)
		}
	}

	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	confirm := map[string]any{"version": 1}
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/me", nil}, {http.MethodGet, "/notice", nil}, {http.MethodPost, "/notice", confirm},
	} {
		if code, reply := s.api(token, route.method, base(s.one)+route.path, route.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Errorf("a token on %s %s = %d %v", route.method, route.path, code, reply)
		}
		s.refused("", route.method, base(s.one)+route.path, route.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, route.method, base(s.two)+route.path, route.body, http.StatusNotFound, "workspace_not_found")
	}
	for _, query := range []string{"?from=today", "?from=2026-12-18&to=2026-12-01", "?from=2020-01-01"} {
		s.refused(s.carol.cookie, http.MethodGet, base(s.one)+"/me"+query, nil, http.StatusBadRequest, "agent_activity_range")
	}
	s.refused(s.carol.cookie, http.MethodPost, base(s.one)+"/notice", map[string]any{"version": 1, "user": s.bob.id}, http.StatusBadRequest, "invalid_json")

	due := func(cookie string) bool {
		t.Helper()
		code, reply := s.browser(cookie, http.MethodGet, base(s.one)+"/notice", nil)
		if code != http.StatusOK || reply["retention_days"] != float64(400) {
			t.Fatalf("notice = %d %v", code, reply)
		}
		_, me := s.browser(cookie, http.MethodGet, "/api/me", nil)
		for _, w := range me["workspaces"].([]any) {
			if m := w.(map[string]any); m["id"] == float64(s.one) && m["agent_activity_notice_due"] != reply["due"] {
				t.Fatalf("the account says due = %v and the notice %v", m["agent_activity_notice_due"], reply["due"])
			}
		}
		return reply["due"].(bool)
	}
	if !due(s.carol.cookie) {
		t.Fatal("the notice is not due at first")
	}
	if code, reply := s.browser(s.carol.cookie, http.MethodPost, base(s.one)+"/notice", confirm); code != http.StatusOK || reply["due"] != false {
		t.Fatalf("confirm = %d %v", code, reply)
	}
	if due(s.carol.cookie) || !due(s.bob.cookie) {
		t.Fatal("carol's confirmation is not hers alone")
	}
	s.byNameOn(s.one)
	if !due(s.carol.cookie) {
		t.Fatal("the notice is not due after the switch changed")
	}
	if got := s.viewedEvents(); got != 0 {
		t.Fatalf("%d view events for members' own reads", got)
	}
}
