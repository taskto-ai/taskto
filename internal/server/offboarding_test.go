package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func offboardingPath(ws, user int64) string {
	return fmt.Sprintf("/api/workspaces/%d/members/%d/offboarding", ws, user)
}

func (s *stack) writes() int64 {
	return s.scalar(`SELECT (SELECT count(*) FROM audit_events) + (SELECT count(*) FROM routines) + (SELECT count(*) FROM access_tokens)`)
}

func TestOnlyAnAdminSessionReadsTheOffboardingReportOfAMemberOfThatWorkspace(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	before := s.writes()
	path := offboardingPath(s.one, s.carol.id)

	s.refused(s.bob.cookie, http.MethodGet, path, nil, http.StatusForbidden, "admin_only")
	s.refused("", http.MethodGet, path, nil, http.StatusUnauthorized, "not_logged_in")
	if code, reply := s.api(token, http.MethodGet, path, nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token read the report: %d %v", code, reply)
	}
	s.refused(s.bob.cookie, http.MethodGet, offboardingPath(s.two, s.alice.id), nil, http.StatusNotFound, "workspace_not_found")
	s.refused(s.alice.cookie, http.MethodGet, offboardingPath(s.two, s.carol.id), nil, http.StatusNotFound, "member_not_found")
	s.refused(s.alice.cookie, http.MethodGet, offboardingPath(s.one, 99999), nil, http.StatusNotFound, "member_not_found")
	s.refused(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members/x/offboarding", s.one), nil, http.StatusNotFound, "member_not_found")

	code, reply := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || reply["member"].(map[string]any)["name"] != "Carol" {
		t.Fatalf("an admin's read = %d %v", code, reply)
	}
	if got := s.writes(); got != before {
		t.Fatalf("reading the report wrote: %d rows before, %d after", before, got)
	}
}

func TestTheOffboardingReportNamesARoutineAndHoldsNoPromptConversationOrToken(t *testing.T) {
	s := newStack(t)
	const marker = "MARKER-5e2b-never-in-a-report"
	s.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Morning brief', ?, '{}', 'always')`,
		s.one, s.carol.id, marker)
	s.exec(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Other place', ?, '{}', 'always')`,
		s.two, s.alice.id, marker)
	conv := s.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9300, ?) RETURNING id`, s.one, s.carol.id, marker)
	s.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, s.bob.id)
	secret, _ := s.newToken(s.carol.cookie, s.one, "laptop")

	code, reply := s.browser(s.alice.cookie, http.MethodGet, offboardingPath(s.one, s.carol.id), nil)
	if code != http.StatusOK {
		t.Fatalf("status %d %v", code, reply)
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{marker, secret, "Other place"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the report holds %q: %s", leak, raw)
		}
	}
	routines := reply["routines"].([]any)
	if len(routines) != 1 || routines[0].(map[string]any)["title"] != "Morning brief" {
		t.Fatalf("routines = %v", routines)
	}
	if tokens := reply["access_tokens"].(map[string]any); tokens["count"] != float64(1) {
		t.Fatalf("tokens = %v", tokens)
	}
	if c := reply["conversations"].(map[string]any); c["shared_by_them"] != float64(1) || c["readers"] != float64(1) {
		t.Fatalf("conversations = %v", c)
	}
}
