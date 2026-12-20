package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func (s *stack) groupModelsPath(ws, group int64) string {
	return fmt.Sprintf("%s/groups/%d", s.agentPolicyPath(ws), group)
}

func (s *stack) newGroup(workspace int64, name string, members ...int64) int64 {
	s.t.Helper()
	group := s.scalar(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, workspace, name)
	for _, m := range members {
		s.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, m)
	}
	return group
}

func (s *stack) groupEvents(workspace int64) int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_policy_group_changed' AND workspace_id = ?`, workspace)
}

func TestOnlyAWorkspaceAdminSessionReachesTheGroupModelListRoutes(t *testing.T) {
	s := newStack(t)
	group := s.newGroup(s.one, "Team", s.bob.id)
	elsewhere := s.newGroup(s.two, "Elsewhere")
	list, one := s.agentPolicyPath(s.one)+"/groups", s.groupModelsPath(s.one, group)
	body := map[string]any{"models": []string{"a/1"}}
	for _, cookie := range []string{s.bob.cookie, s.carol.cookie} {
		s.refused(cookie, http.MethodGet, list, nil, http.StatusForbidden, "admin_only")
		s.refused(cookie, http.MethodPut, one, body, http.StatusForbidden, "admin_only")
		s.refused(cookie, http.MethodDelete, one, nil, http.StatusForbidden, "admin_only")
	}
	s.refused("", http.MethodGet, list, nil, http.StatusUnauthorized, "not_logged_in")
	s.refused("", http.MethodPut, one, body, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.agentPolicyPath(s.two)+"/groups", nil, http.StatusNotFound, "workspace_not_found")

	s.refused(s.alice.cookie, http.MethodPut, s.groupModelsPath(s.one, elsewhere), body, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, s.groupModelsPath(s.one, elsewhere), nil, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodPut, s.groupModelsPath(s.one, group+100), body, http.StatusNotFound, "scim_group_not_found")
	s.refused(s.alice.cookie, http.MethodPut, s.agentPolicyPath(s.one)+"/groups/x", body, http.StatusNotFound, "scim_group_not_found")

	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	for method, payload := range map[string]any{http.MethodGet: nil, http.MethodPut: body, http.MethodDelete: nil} {
		path := one
		if method == http.MethodGet {
			path = list
		}
		if code, reply := s.api(token, method, path, payload); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token %s: %d %v", method, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM agent_policy_group_models`); got != 0 {
		t.Fatalf("%d lists written by refused requests", got)
	}
	if got := s.groupEvents(s.one) + s.groupEvents(s.two); got != 0 {
		t.Fatalf("%d audit events for refused requests", got)
	}
}

func TestAnAdminSavesReadsAndClearsAGroupModelListAndItIsAudited(t *testing.T) {
	s := newStack(t)
	group := s.newGroup(s.one, "Secret team name", s.bob.id)
	list, one := s.agentPolicyPath(s.one)+"/groups", s.groupModelsPath(s.one, group)

	code, got := s.browser(s.alice.cookie, http.MethodGet, list, nil)
	groups, _ := got["groups"].([]any)
	if code != http.StatusOK || len(groups) != 1 || fmt.Sprint(groups[0]) != fmt.Sprintf("map[id:%d members:1 models:[] name:Secret team name updated_at:<nil>]", group) {
		t.Fatalf("before = %d %v", code, got)
	}
	code, saved := s.browser(s.alice.cookie, http.MethodPut, one, map[string]any{"models": []string{"teamtwo/slow-model", "teamone/fast-model", "teamone/fast-model"}})
	if code != http.StatusOK || fmt.Sprint(saved["models"]) != "[teamone/fast-model teamtwo/slow-model]" || saved["updated_at"] == nil || saved["members"] != float64(1) {
		t.Fatalf("saved = %d %v", code, saved)
	}
	if code, same := s.browser(s.alice.cookie, http.MethodPut, one, map[string]any{"models": []string{"teamone/fast-model", "teamtwo/slow-model"}}); code != http.StatusOK || fmt.Sprint(same) != fmt.Sprint(saved) || s.groupEvents(s.one) != 1 {
		t.Fatalf("saving it again = %d %v, %d events", code, same, s.groupEvents(s.one))
	}
	var details, target string
	if err := s.db.QueryRow(`SELECT details, target_type || ':' || target_id FROM audit_events WHERE action = 'agent_policy_group_changed'`).Scan(&details, &target); err != nil {
		t.Fatal(err)
	}
	if target != fmt.Sprintf("scim_group:%d", group) || strings.Contains(details, "teamone/fast-model") || strings.Contains(details, "Secret") {
		t.Fatalf("event %s %s", target, details)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"model name": "teamone/fast-model", "group name": "Secret team name"})

	code, cleared := s.browser(s.alice.cookie, http.MethodDelete, one, nil)
	if code != http.StatusOK || fmt.Sprint(cleared["models"]) != "[]" || cleared["updated_at"] != nil || s.groupEvents(s.one) != 2 {
		t.Fatalf("cleared = %d %v, %d events", code, cleared, s.groupEvents(s.one))
	}
	for name, body := range map[string]map[string]any{
		"missing":  {},
		"a name":   {"models": []string{""}},
		"too many": {"models": make([]string, 201)},
		"unknown":  {"models": []string{"a/1"}, "extra": 1},
	} {
		if name == "too many" {
			for i := range body["models"].([]string) {
				body["models"].([]string)[i] = fmt.Sprintf("a/%d", i)
			}
		}
		if code, reply := s.browser(s.alice.cookie, http.MethodPut, one, body); code != http.StatusBadRequest {
			t.Errorf("%s = %d %v", name, code, reply)
		}
	}
	if s.groupEvents(s.one) != 2 {
		t.Fatal("a refused save was audited")
	}
}

func TestAnAssistantTokenIsLimitedByItsOwnersGroupModelList(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	group := s.newGroup(s.one, "Team", s.alice.id)
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.groupModelsPath(s.one, group), map[string]any{"models": []string{"other/model"}}); code != http.StatusOK {
		t.Fatalf("group list = %d %v", code, reply)
	}
	made, sent := rt.made, len(rt.inputs)
	s.wantModelDenied(raw, "open_conversation", map[string]any{"prompt": "second", "provider": "test", "model": "small"})
	s.wantModelDenied(raw, "open_conversations", map[string]any{"conversations": []map[string]any{{"key": "a", "prompt": "batch", "provider": "test", "model": "small"}}})
	if rt.made != made || len(rt.inputs) != sent {
		t.Fatalf("the runtime made %d conversations and got %d inputs after a refusal", rt.made-made, len(rt.inputs)-sent)
	}
	s.exec(`DELETE FROM scim_group_members WHERE group_id = ?`, group)
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "free again", "provider": "test", "model": "small"})
}
