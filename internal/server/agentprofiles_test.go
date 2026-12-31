package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func personalAgents(ws int64) string { return fmt.Sprintf("/api/me/workspaces/%d/agents", ws) }
func teamAgents(ws, team int64) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/agents", ws, team)
}
func companyAgents(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/agents", ws) }

func agentDraft(name string) map[string]any {
	return map[string]any{"name": name, "title": "Sales assistant", "icon": "boards", "description": "Prepare quotes", "instructions": "Private guidance for " + name}
}

func (s *stack) saveAgent(cookie, path string, draft map[string]any) string {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodPost, path, draft)
	if code != http.StatusCreated || body["instructions"] != draft["instructions"] || body["skill_ids"] == nil {
		s.t.Fatalf("create agent = %d %v", code, body)
	}
	return fmt.Sprintf("%s/%d", path, id(body["id"]))
}

func (s *stack) listAgents(cookie, path string) []any {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || body["agents"] == nil {
		s.t.Fatalf("list agents = %d %v", code, body)
	}
	return body["agents"].([]any)
}

func TestAgentProfilePermissionsAndPicker(t *testing.T) {
	s := newStack(t)
	mine, team, company := personalAgents(s.one), teamAgents(s.one, s.team), companyAgents(s.one)
	personal := s.saveAgent(s.bob.cookie, mine, agentDraft("writer"))
	shared := s.saveAgent(s.bob.cookie, team, agentDraft("writer"))
	wide := s.saveAgent(s.alice.cookie, company, agentDraft("writer"))
	s.saveAgent(s.alice.cookie, companyAgents(s.two), agentDraft("other"))
	s.saveAgent(s.carol.cookie, teamAgents(s.one, s.secret), agentDraft("hidden"))
	draft := agentDraft("disabled")
	draft["enabled"] = false
	s.saveAgent(s.bob.cookie, mine, draft)
	if len(s.listAgents(s.bob.cookie, mine)) != 2 || len(s.listAgents(s.alice.cookie, mine)) != 0 {
		t.Fatal("wrong management list")
	}
	for _, cookie := range []string{s.alice.cookie, s.carol.cookie} {
		s.refused(cookie, "PATCH", personal, draft, 404, "agent_profile_not_found")
		s.refused(cookie, "DELETE", personal, nil, 404, "agent_profile_not_found")
	}
	s.refused(s.bob.cookie, "POST", company, draft, 403, "admin_only")
	s.refused(s.bob.cookie, "DELETE", wide, nil, 403, "admin_only")
	s.refused(s.bob.cookie, "GET", companyAgents(s.two)+"/available", nil, 404, "workspace_not_found")
	s.refused(s.bob.cookie, "POST", teamAgents(s.one, s.bob.private), draft, 404, "space_not_found")
	s.refused(s.carol.cookie, "GET", team, nil, 404, "space_not_found")
	s.exec("INSERT INTO space_members(space_id,user_id,role) VALUES(?,?,'viewer')", s.team, s.carol.id)
	if a := s.listAgents(s.carol.cookie, team); len(a) != 1 || a[0].(map[string]any)["instructions"] != "Private guidance for writer" {
		t.Fatalf("reader: %v", a)
	}
	s.refused(s.carol.cookie, "PATCH", shared, draft, 403, "space_read_only")
	s.refused(s.carol.cookie, "DELETE", shared, nil, 403, "space_read_only")
	picker := company + "/available"
	choices := s.listAgents(s.bob.cookie, picker)
	if len(choices) != 3 {
		t.Fatalf("picker: %v", choices)
	}
	for i, scope := range []string{"user", "space", "workspace"} {
		a := choices[i].(map[string]any)
		if a["scope"] != scope || a["name"] != "writer" || a["instructions"] != nil || a["skill_ids"] != nil || a["skills_mode"] != nil || scope == "space" && (a["space_name"] != "Team" || id(a["space_id"]) != s.team) {
			t.Errorf("choice %d: %v", i, a)
		}
	}
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	if status, body := s.api(token, "GET", picker, nil); status != 403 || body["code"] != "token_refused" {
		t.Fatalf("token: %d %v", status, body)
	}
	s.exec("UPDATE spaces SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=?", s.team)
	s.refused(s.bob.cookie, "PATCH", shared, draft, 403, "space_archived")
	s.exec("DELETE FROM space_members WHERE space_id=? AND user_id=?", s.team, s.bob.id)
	if a := s.listAgents(s.bob.cookie, picker); len(a) != 2 {
		t.Errorf("after revocation: %v", a)
	}
	s.refused(s.bob.cookie, "GET", team, nil, 404, "space_not_found")
}

func TestAgentProfileSkillBoundariesAndRollback(t *testing.T) {
	s := newStack(t)
	mine, team, company := personalAgents(s.one), teamAgents(s.one, s.team), companyAgents(s.one)
	own := s.makeSkill(s.bob.cookie, s.mySkills(s.one, ""), "mine")
	peer := s.makeSkill(s.carol.cookie, s.mySkills(s.one, ""), "other")
	local := s.makeSkill(s.bob.cookie, s.spaceSkills(s.one, s.team, ""), "local")
	hidden := s.makeSkill(s.carol.cookie, s.spaceSkills(s.one, s.secret, ""), "hidden")
	wide := s.makeSkill(s.alice.cookie, s.workspaceSkills(s.one, ""), "wide")
	other := s.makeSkill(s.alice.cookie, s.workspaceSkills(s.two, ""), "other")
	draft := agentDraft("quote")
	draft["skills_mode"] = "selected"
	for _, test := range []struct {
		cookie, path string
		ids          []int64
	}{
		{s.bob.cookie, mine, []int64{peer}}, {s.bob.cookie, mine, []int64{hidden}}, {s.bob.cookie, mine, []int64{wide, wide}},
		{s.bob.cookie, team, []int64{own}}, {s.bob.cookie, team, []int64{hidden}},
		{s.alice.cookie, company, []int64{other}}, {s.alice.cookie, company, []int64{local}},
	} {
		draft["skill_ids"] = test.ids
		s.refused(test.cookie, "POST", test.path, draft, 400, "agent_profile_skills_invalid")
	}
	draft["skill_ids"] = []int64{wide, own, local}
	path := s.saveAgent(s.bob.cookie, mine, draft)
	draft["skill_ids"] = []int64{local, wide}
	s.saveAgent(s.bob.cookie, team, draft)
	draft["skill_ids"] = []int64{wide}
	s.saveAgent(s.alice.cookie, company, draft)
	s.refused(s.bob.cookie, "PATCH", path, map[string]any{"title": "Changed", "skill_ids": []int64{peer}}, 400, "agent_profile_skills_invalid")
	a := s.listAgents(s.bob.cookie, mine)[0].(map[string]any)
	if a["title"] != draft["title"] || fmt.Sprint(a["skill_ids"]) != fmt.Sprint([]int64{wide, own, local}) {
		t.Fatal(a)
	}
	s.hooks.BeforeBegin(func() { s.exec("DELETE FROM space_members WHERE space_id=? AND user_id=?", s.team, s.bob.id) })
	s.refused(s.bob.cookie, "PATCH", path, map[string]any{"title": "Lost access"}, 400, "agent_profile_skills_invalid")
	if code, body := s.browser(s.bob.cookie, "PATCH", path, map[string]any{"skills_mode": "all"}); code != 200 || len(body["skill_ids"].([]any)) != 0 {
		t.Fatalf("reset: %d %v", code, body)
	}
}

func TestAgentProfileValidationAndOwnerLimit(t *testing.T) {
	s := newStack(t)
	mine := personalAgents(s.one)
	for _, test := range []struct {
		field string
		value any
		code  string
	}{
		{"scope", "workspace", "invalid_json"}, {"model", "upgrade", "invalid_json"}, {"grants", true, "invalid_json"}, {"starter", "sales-assistant", "invalid_json"},
		{"name", "UPPER", "agent_profile_name_invalid"}, {"name", "a", "agent_profile_name_invalid"}, {"title", strings.Repeat("á", 101), "agent_profile_title_length"},
		{"description", "line\nbreak", "agent_profile_description_length"}, {"description", strings.Repeat("d", 301), "agent_profile_description_length"},
		{"instructions", strings.Repeat("é", 8192) + "x", "agent_profile_instructions_invalid"}, {"instructions", "a\x00b", "agent_profile_instructions_invalid"},
		{"instructions", "a\x1bb", "agent_profile_instructions_invalid"}, {"icon", "<svg>", "agent_profile_icon_invalid"},
		{"skills_mode", "none", "agent_profile_skills_invalid"}, {"skill_ids", []int64{1}, "agent_profile_skills_invalid"},
	} {
		draft := agentDraft("sales-assistant")
		draft[test.field] = test.value
		s.refused(s.bob.cookie, "POST", mine, draft, 400, test.code)
	}
	draft := agentDraft("sales-assistant")
	draft["instructions"] = strings.Repeat("é", 8192)
	draft["title"] = strings.Repeat("á", 100)
	path := s.saveAgent(s.bob.cookie, mine, draft)
	s.refused(s.bob.cookie, "POST", mine, draft, 409, "agent_profile_name_taken")
	s.refused(s.bob.cookie, "PATCH", path, map[string]any{}, 400, "bad_request")
	s.refused(s.bob.cookie, "PATCH", path, map[string]any{"model": "upgrade"}, 400, "invalid_json")
	s.exec(`WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<99)
 INSERT INTO agent_profiles(workspace_id,scope,user_id,name,title,description,instructions)
 SELECT ?,'user',?,'draft-'||n,'Title','Short','Text' FROM seq`, s.one, s.bob.id)
	s.refused(s.bob.cookie, "POST", mine, agentDraft("another"), 409, "too_many_agent_profiles")
	s.saveAgent(s.carol.cookie, mine, agentDraft("another"))
}

func TestAgentProfileAuditAndWriteRecheck(t *testing.T) {
	s := newStack(t)
	draft := agentDraft("writer")
	personal := s.saveAgent(s.bob.cookie, personalAgents(s.one), draft)
	shared := s.saveAgent(s.bob.cookie, teamAgents(s.one, s.team), draft)
	wide := s.saveAgent(s.alice.cookie, companyAgents(s.one), draft)
	for _, path := range []string{personal, shared} {
		if code, body := s.browser(s.bob.cookie, "PATCH", path, map[string]any{"instructions": "New guidance", "enabled": false}); code != 200 || body["enabled"] != false {
			t.Fatalf("patch: %d %v", code, body)
		}
		if code, _ := s.browser(s.bob.cookie, "DELETE", path, nil); code != 204 {
			t.Fatal(code)
		}
	}
	s.hooks.BeforeBegin(func() { s.demote(s.alice.id) })
	s.refused(s.alice.cookie, "DELETE", wide, nil, 403, "admin_only")
	if got := [3]int64{s.auditCount("agent_profile_created"), s.auditCount("agent_profile_updated"), s.auditCount("agent_profile_removed")}; got != [3]int64{3, 2, 2} {
		t.Fatalf("audit counts: %v", got)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE target_type='agent_profile' AND json_extract(details,'$.scope')='user' AND json_extract(details,'$.name') IS NULL`); n != 3 {
		t.Fatalf("%d events of the personal profile without its name, want 3", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE target_type='agent_profile' AND
 (details LIKE '%guidance%' OR details LIKE '%Sales assistant%' OR target_created_at IS NULL)`); n != 0 {
		t.Fatal("private content or missing timestamp")
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='agent_profile_updated' AND json_extract(details,'$.fields')='["enabled","instructions"]' AND json_extract(details,'$.scope')='space' AND json_extract(details,'$.name')='writer'`); n != 1 {
		t.Fatal("missing changed fields")
	}
}
