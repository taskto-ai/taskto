package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/providers"
)

func (s *stack) agentPolicyPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/agent-policy", ws)
}

func agentPolicyBody(version int, mod func(map[string]any)) map[string]any {
	body := map[string]any{
		"version": version, "denied_classes": []string{}, "approval_classes": []string{}, "allowed_models": []string{}, "deny_personal_providers": false,
		"deny_personal_cli_logins": false, "allow_all": "owner_may", "denied_spaces": []map[string]int64{},
	}
	if mod != nil {
		mod(body)
	}
	return body
}

func (s *stack) spaceRef(space int64) map[string]int64 {
	return map[string]int64{"id": space, "generation": s.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)}
}

func (s *stack) agentPolicyEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_policy_changed'`)
}

func TestOnlyAWorkspaceAdminSessionReachesTheAgentPolicyRoutes(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	body := agentPolicyBody(0, func(b map[string]any) { b["allow_all"] = "never" })
	for _, cookie := range []string{s.bob.cookie, s.carol.cookie} {
		s.refused(cookie, http.MethodGet, path, nil, http.StatusForbidden, "admin_only")
		s.refused(cookie, http.MethodPut, path, body, http.StatusForbidden, "admin_only")
	}
	s.refused("", http.MethodGet, path, nil, http.StatusUnauthorized, "not_logged_in")
	s.refused("", http.MethodPut, path, body, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.agentPolicyPath(s.two), nil, http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodPut, s.agentPolicyPath(s.two), body, http.StatusNotFound, "workspace_not_found")
	s.refused(s.carol.cookie, http.MethodPut, s.agentPolicyPath(99999), body, http.StatusNotFound, "workspace_not_found")

	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.two, s.bob.id)
	s.refused(s.bob.cookie, http.MethodPut, path, body, http.StatusForbidden, "admin_only")
	if code, _ := s.browser(s.bob.cookie, http.MethodPut, s.agentPolicyPath(s.two), body); code != http.StatusOK {
		t.Fatalf("an admin of the other workspace = %d", code)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || got["version"] != float64(0) {
		t.Fatalf("another workspace's policy reached this one: %d %v", code, got)
	}

	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		var payload any
		if method == http.MethodPut {
			payload = body
		}
		if code, reply := s.api(token, method, path, payload); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token %s the policy: %d %v", method, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM agent_policies WHERE workspace_id = ?`, s.one); got != 0 {
		t.Fatalf("%d policies written by refused requests", got)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_policy_changed' AND workspace_id = ?`, s.one); got != 0 {
		t.Fatalf("%d audit events for refused requests", got)
	}
}

func TestAnAdminReadsAndWritesTheAgentPolicyAndItIsAudited(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	code, empty := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || empty["version"] != float64(0) || empty["allow_all"] != "owner_may" || empty["updated_at"] != nil {
		t.Fatalf("no policy = %d %v", code, empty)
	}
	for _, list := range []string{"denied_classes", "approval_classes", "allowed_models", "denied_spaces"} {
		if got, ok := empty[list].([]any); !ok || len(got) != 0 {
			t.Fatalf("%s = %v", list, empty[list])
		}
	}

	code, saved := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) {
		b["denied_classes"] = []string{"destructive", "computer"}
		b["approval_classes"] = []string{"write", "browser", "write"}
		b["allowed_models"] = []string{"team/fast"}
		b["deny_personal_cli_logins"] = true
		b["allow_all"] = "never"
		b["denied_spaces"] = []map[string]int64{s.spaceRef(s.secret)}
	}))
	if code != http.StatusOK || saved["version"] != float64(1) || saved["updated_at"] == nil || saved["allow_all"] != "never" || saved["deny_personal_cli_logins"] != true {
		t.Fatalf("saved = %d %v", code, saved)
	}
	if got := fmt.Sprint(saved["denied_classes"], saved["approval_classes"], saved["allowed_models"], saved["denied_spaces"]); got != fmt.Sprint([]any{"computer", "destructive"}, []any{"browser", "write"}, []any{"team/fast"}, []any{map[string]any{"id": float64(s.secret), "generation": float64(s.spaceRef(s.secret)["generation"])}}) {
		t.Fatalf("lists = %s", got)
	}
	code, again := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || fmt.Sprint(again) != fmt.Sprint(saved) {
		t.Fatalf("read back = %d %v, want %v", code, again, saved)
	}

	var actor, target int64
	var raw string
	if err := s.db.QueryRow(`SELECT actor_id, target_id, details FROM audit_events WHERE action = 'agent_policy_changed'`).Scan(&actor, &target, &raw); err != nil {
		t.Fatal(err)
	}
	var details map[string]any
	_ = json.Unmarshal([]byte(raw), &details)
	if actor != s.alice.id || target != s.one || details["version"] != float64(1) || fmt.Sprint(details["fields"]) != "[denied_classes approval_classes allowed_models deny_personal_cli_logins allow_all denied_spaces]" {
		t.Fatalf("event = %d %d %s", actor, target, raw)
	}
	if _, there := details["approval_classes"]; there {
		t.Fatalf("the audit event carries the approval classes' values: %s", raw)
	}
	if _, there := details["allowed_models"].(string); there || details["allowed_models"] != float64(1) {
		t.Fatalf("the audit event carries the models' names: %s", raw)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"model name": "team/fast"})

	if code, same := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(1, func(b map[string]any) {
		b["denied_classes"] = []string{"computer", "destructive"}
		b["approval_classes"] = []string{"browser", "write"}
		b["allowed_models"] = []string{"team/fast"}
		b["deny_personal_cli_logins"] = true
		b["allow_all"] = "never"
		b["denied_spaces"] = []map[string]int64{s.spaceRef(s.secret)}
	})); code != http.StatusOK || same["version"] != float64(1) || s.agentPolicyEvents() != 1 {
		t.Fatalf("saving it again = %d %v, %d events", code, same, s.agentPolicyEvents())
	}
}

func TestAStaleAgentPolicyVersionIs409WithTheCurrentPolicy(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) { b["allow_all"] = "never" })); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	code, stale := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) { b["denied_classes"] = []string{"read"} }))
	current, _ := stale["current"].(map[string]any)
	if code != http.StatusConflict || stale["code"] != "agent_policy_changed" || current["version"] != float64(1) || current["allow_all"] != "never" {
		t.Fatalf("stale = %d %v", code, stale)
	}
	if got := s.agentPolicyEvents(); got != 1 {
		t.Fatalf("%d audit events", got)
	}
}

func TestAnInvalidAgentPolicyIs400WithAReasonAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	for reason, mod := range map[string]func(map[string]any){
		"unknown_class":  func(b map[string]any) { b["denied_classes"] = []string{"magic"} },
		"approval_class": func(b map[string]any) { b["approval_classes"] = []string{"read"} },
		"model":          func(b map[string]any) { b["allowed_models"] = []string{""} },
		"allow_all":      func(b map[string]any) { b["allow_all"] = "maybe" },
		"space_changed": func(b map[string]any) {
			ref := s.spaceRef(s.secret)
			ref["generation"]++
			b["denied_spaces"] = []map[string]int64{ref}
		},
		"space":         func(b map[string]any) { b["denied_spaces"] = []map[string]int64{s.spaceRef(s.alicePrivate2)} },
		"missing_field": func(b map[string]any) { delete(b, "denied_spaces") },
	} {
		code, got := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, mod))
		params, _ := got["params"].(map[string]any)
		if code != http.StatusBadRequest || got["code"] != "agent_policy_invalid" || params["reason"] != reason {
			t.Errorf("%s = %d %v", reason, code, got)
		}
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) { delete(b, "approval_classes") })); code != http.StatusBadRequest || fmt.Sprint(got["params"]) != "map[reason:missing_field]" {
		t.Errorf("a body without approval_classes = %d %v", code, got)
	}
	s.refused(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) { b["surprise"] = true }), http.StatusBadRequest, "invalid_json")
	if got := s.scalar(`SELECT count(*) FROM agent_policies`) + s.agentPolicyEvents(); got != 0 {
		t.Fatalf("%d rows or events after refusals", got)
	}
}

func TestASavedAgentPolicyGrantsNoAccessToAnything(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	aliceMine := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.alice.private)
	secret := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.secret)
	s.refused(s.carol.cookie, http.MethodGet, aliceMine, nil, http.StatusNotFound, "space_not_found")
	s.refused(s.bob.cookie, http.MethodGet, secret, nil, http.StatusNotFound, "space_not_found")

	permissive := agentPolicyBody(0, func(b map[string]any) {
		b["allowed_models"] = []string{"team/fast", "team/slow"}
		b["denied_classes"] = []string{}
	})
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, permissive); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	svc := agentpolicy.New(s.db)
	ctx := context.Background()
	for _, space := range []int64{s.alice.private, s.secret} {
		d, err := svc.Admit(ctx, agentpolicy.Request{Workspace: s.one, Kind: agentpolicy.KindSpaceAccess, Space: space})
		if err != nil || !d.Allowed {
			t.Fatalf("the policy refuses space %d: %+v, %v", space, d, err)
		}
	}
	s.refused(s.carol.cookie, http.MethodGet, aliceMine, nil, http.StatusNotFound, "space_not_found")
	s.refused(s.bob.cookie, http.MethodGet, secret, nil, http.StatusNotFound, "space_not_found")
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, aliceMine, nil); code != http.StatusOK {
		t.Fatalf("alice lost her own space: %d", code)
	}

	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(1, func(b map[string]any) {
		b["denied_spaces"] = []map[string]int64{s.spaceRef(s.secret)}
		b["denied_classes"] = []string{"read", "write", "destructive", "external", "browser", "computer"}
	})); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	if d, err := svc.Admit(ctx, agentpolicy.Request{Workspace: s.one, Kind: agentpolicy.KindSpaceAccess, Space: s.secret}); err != nil || d.Allowed {
		t.Fatalf("a denied space is admitted: %+v, %v", d, err)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, secret, nil); code != http.StatusOK {
		t.Fatalf("the policy took a member's own access to a space away: %d", code)
	}
}

func TestTheSpacesAnAdminMayDenyAreTheSharedSpacesWithTheirGeneration(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one) + "/spaces"
	code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	spaces, _ := got["spaces"].([]any)
	if code != http.StatusOK || len(spaces) == 0 {
		t.Fatalf("%d %v", code, got)
	}
	want := s.spaceRef(s.secret)
	var found bool
	for _, raw := range spaces {
		space, _ := raw.(map[string]any)
		if space["id"] == float64(s.alice.private) || space["id"] == float64(s.alicePrivate2) {
			t.Fatalf("a private space is offered: %v", space)
		}
		if space["id"] == float64(want["id"]) {
			found = space["generation"] == float64(want["generation"])
		}
	}
	if !found {
		t.Fatalf("the shared space is not offered with its generation: %v", spaces)
	}
	s.refused(s.bob.cookie, http.MethodGet, path, nil, http.StatusForbidden, "admin_only")
	s.refused("", http.MethodGet, path, nil, http.StatusUnauthorized, "not_logged_in")
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodGet, path, nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token reads the spaces: %d %v", code, reply)
	}
}

func TestTheLongestValidAgentPolicyIsSavedByTheRouteAndNeverFails(t *testing.T) {
	s := newStack(t)
	path := s.agentPolicyPath(s.one)
	models := make([]string, agentpolicy.MaxModels)
	for i := range models {
		number := fmt.Sprint(i)
		models[i] = strings.Repeat("<", providers.MaxModelUnits-len(number)) + number
	}
	code, got := s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(0, func(b map[string]any) { b["allowed_models"] = models }))
	if code != http.StatusOK {
		t.Fatalf("a valid policy = %d %v", code, got)
	}
	separators := make([]string, agentpolicy.MaxModels)
	for i := range separators {
		number := fmt.Sprint(i)
		separators[i] = strings.Repeat("\u2028", providers.MaxModelUnits-len(number)) + number
	}
	code, got = s.browser(s.alice.cookie, http.MethodPut, path, agentPolicyBody(1, func(b map[string]any) { b["allowed_models"] = separators }))
	if code != http.StatusOK || got["version"] != float64(2) {
		t.Fatalf("line separators = %d %v", code, got)
	}
}
