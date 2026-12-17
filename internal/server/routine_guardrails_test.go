package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/routines"
)

type routineCheck struct {
	result routines.CheckResult
	calls  int
}

func (c *routineCheck) Check(context.Context, int64, int64, string) (routines.CheckResult, error) {
	c.calls++
	return c.result, nil
}

func newGuardStack(t *testing.T) (*stack, *routineCheck) {
	t.Helper()
	check := &routineCheck{result: routines.CheckResult{Output: "news"}}
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		svc := routines.New(d)
		svc.SetChecker(check)
		o.Routines = svc
	})
	return s, check
}

func (s *stack) adminRoutinesPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/admin/routines%s", ws, tail)
}

func TestOnlyAWorkspaceAdminReachesTheAdminRoutinesRoutes(t *testing.T) {
	s, _ := newGuardStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.adminRoutinesPath(s.one, fmt.Sprintf("/%d", mine))
	for name, cookie := range map[string]string{"bob, the owner": s.bob.cookie, "carol, a member": s.carol.cookie} {
		s.refused(cookie, http.MethodGet, s.adminRoutinesPath(s.one, ""), nil, http.StatusForbidden, "admin_only")
		s.refused(cookie, http.MethodPatch, one, map[string]any{"enabled": false}, http.StatusForbidden, "admin_only")
		if got := s.scalar(`SELECT count(*) FROM routines WHERE id = ? AND paused_at IS NULL`, mine); got != 1 {
			t.Fatalf("%s turned the routine off", name)
		}
	}
	s.refused("", http.MethodGet, s.adminRoutinesPath(s.one, ""), nil, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.adminRoutinesPath(s.two, ""), nil, http.StatusNotFound, "workspace_not_found")
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'routine_admin_set'`); got != 0 {
		t.Fatalf("%d audit events for refused requests", got)
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodGet, s.adminRoutinesPath(s.one, ""), nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token listed the routines: %d %v", code, reply)
	}
}

func TestAnAdminListsAndSwitchesAMembersRoutineAndItIsAudited(t *testing.T) {
	s, _ := newGuardStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.adminRoutinesPath(s.one, fmt.Sprintf("/%d", mine))

	code, list := s.browser(s.alice.cookie, http.MethodGet, s.adminRoutinesPath(s.one, ""), nil)
	rows, _ := list["routines"].([]any)
	if code != http.StatusOK || len(rows) != 1 {
		t.Fatalf("list = %d %v", code, list)
	}
	row := rows[0].(map[string]any)
	if row["title"] != "Morning" || id(row["owner_id"]) != s.bob.id || row["paused_at"] != nil {
		t.Fatalf("row = %v", row)
	}
	for _, secret := range []string{"prompt", "precheck"} {
		if _, there := row[secret]; there {
			t.Fatalf("the admin's list carries %q", secret)
		}
	}

	code, off := s.browser(s.alice.cookie, http.MethodPatch, one, map[string]any{"enabled": false})
	if code != http.StatusOK || off["paused_at"] == nil || off["paused_reason"] != "admin" || off["next_run_at"] != nil {
		t.Fatalf("off = %d %v", code, off)
	}
	s.refused(s.bob.cookie, http.MethodPatch, s.routinesPath(s.one, fmt.Sprintf("/%d", mine)), map[string]any{"paused": false}, http.StatusConflict, "routine_admin_paused")
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'routine_admin_set' AND actor_id = ? AND target_id = ?`, s.alice.id, mine); got != 1 {
		t.Fatalf("%d audit events", got)
	}
	s.refused(s.alice.cookie, http.MethodPatch, one, map[string]any{}, http.StatusBadRequest, "bad_request")
	s.refused(s.alice.cookie, http.MethodPatch, s.adminRoutinesPath(s.one, "/0"), map[string]any{"enabled": true}, http.StatusNotFound, "routine_not_found")

	code, on := s.browser(s.alice.cookie, http.MethodPatch, one, map[string]any{"enabled": true})
	if code != http.StatusOK || on["paused_at"] != nil || on["next_run_at"] == nil {
		t.Fatalf("on = %d %v", code, on)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'routine_admin_set'`); got != 2 {
		t.Fatalf("%d audit events", got)
	}
}

func TestAnAdminOfAnotherWorkspaceCannotSwitchARoutine(t *testing.T) {
	s, _ := newGuardStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	s.refused(s.alice.cookie, http.MethodPatch, s.adminRoutinesPath(s.two, fmt.Sprintf("/%d", mine)), map[string]any{"enabled": false}, http.StatusNotFound, "routine_not_found")
	if got := s.scalar(`SELECT count(*) FROM routines WHERE id = ? AND paused_at IS NULL`, mine); got != 1 {
		t.Fatal("the routine was switched from another workspace")
	}
}

func TestTheCheckAndFixRoutesAreTheOwnersAlone(t *testing.T) {
	s, check := newGuardStack(t)
	body := routineBody("Checked")
	body["precheck"] = "echo news"
	code, made := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body)
	if code != http.StatusCreated || made["precheck"] != "echo news" {
		t.Fatalf("create = %d %v", code, made)
	}
	mine := id(made["id"])
	checkPath := s.routinesPath(s.one, fmt.Sprintf("/%d/check", mine))
	fixPath := s.routinesPath(s.one, fmt.Sprintf("/%d/fix", mine))
	for name, cookie := range map[string]string{"carol, a member": s.carol.cookie, "alice, an admin": s.alice.cookie} {
		s.refused(cookie, http.MethodPost, checkPath, map[string]any{}, http.StatusNotFound, "routine_not_found")
		s.refused(cookie, http.MethodGet, fixPath, nil, http.StatusNotFound, "routine_not_found")
		if check.calls != 0 {
			t.Fatalf("%s ran another person's command", name)
		}
	}
	s.refused(s.alice.cookie, http.MethodPost, s.routinesPath(s.two, fmt.Sprintf("/%d/check", mine)), map[string]any{}, http.StatusNotFound, "routine_not_found")
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodPost, checkPath, map[string]any{}); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token ran the check: %d %v", code, reply)
	}
	if code, reply := s.api(token, http.MethodGet, fixPath, nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token read the fix: %d %v", code, reply)
	}

	code, got := s.browser(s.bob.cookie, http.MethodPost, checkPath, map[string]any{})
	if code != http.StatusOK || got["state"] != "news" || check.calls != 1 {
		t.Fatalf("check = %d %v (%d calls)", code, got, check.calls)
	}
	s.refused(s.bob.cookie, http.MethodPost, checkPath, map[string]any{}, http.StatusTooManyRequests, "routine_check_busy")
	code, fix := s.browser(s.bob.cookie, http.MethodGet, fixPath, nil)
	last, _ := fix["last_check"].(map[string]any)
	if code != http.StatusOK || fix["title"] != "Checked" || fix["precheck"] != "echo news" || fix["prompt"] != body["prompt"] || last["state"] != "news" || last["log"] != "news" {
		t.Fatalf("fix = %d %v", code, fix)
	}
	s.refused(s.bob.cookie, http.MethodPost, checkPath, map[string]any{"x": 1}, http.StatusBadRequest, "invalid_json")
}

func TestARoutinePrecheckIsValidatedByTheRoutes(t *testing.T) {
	s, _ := newGuardStack(t)
	body := routineBody("Long")
	body["precheck"] = strings.Repeat("a", routines.MaxPrecheck+1)
	s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body, http.StatusBadRequest, "routine_precheck_invalid")
	mine := s.makeRoutine(s.bob.cookie, s.one, "Plain")
	s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, fmt.Sprintf("/%d/check", mine)), map[string]any{}, http.StatusBadRequest, "routine_no_precheck")
	s.refused(s.bob.cookie, http.MethodPatch, s.routinesPath(s.one, fmt.Sprintf("/%d", mine)), map[string]any{"precheck": "x\x00y"}, http.StatusBadRequest, "routine_precheck_invalid")
}

func TestTheAdminsRepliesNeverCarryACheckLog(t *testing.T) {
	s, check := newGuardStack(t)
	check.result = routines.CheckResult{Output: "SECRET-LOG-MARKER"}
	body := routineBody("Logged")
	body["precheck"] = "echo marker"
	code, made := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, made)
	}
	mine := id(made["id"])
	code, got := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, fmt.Sprintf("/%d/check", mine)), map[string]any{})
	if code != http.StatusOK || got["log"] != "SECRET-LOG-MARKER" {
		t.Fatalf("the owner's check = %d %v", code, got)
	}
	_, list := s.browser(s.alice.cookie, http.MethodGet, s.adminRoutinesPath(s.one, ""), nil)
	_, off := s.browser(s.alice.cookie, http.MethodPatch, s.adminRoutinesPath(s.one, fmt.Sprintf("/%d", mine)), map[string]any{"enabled": false})
	for name, reply := range map[string]map[string]any{"list": list, "toggle": off} {
		raw, err := json.Marshal(reply)
		if err != nil || strings.Contains(string(raw), "SECRET-LOG-MARKER") || !strings.Contains(string(raw), `"state":"news"`) {
			t.Fatalf("the admin's %s = %s, %v", name, raw, err)
		}
	}
}
