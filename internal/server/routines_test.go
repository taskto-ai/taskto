package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/routines"
)

func newRoutinesStack(t *testing.T) *stack {
	t.Helper()
	return newStackDB(t, func(o *Options, d *sql.DB) { o.Routines = routines.New(d) })
}

func (s *stack) routinesPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/routines%s", ws, tail)
}

func routineBody(title string) map[string]any {
	return map[string]any{
		"title": title, "prompt": "Summarize what changed on my boards.", "notify": "agent",
		"calendar": map[string]any{"days": []string{"mon", "tue", "wed", "thu", "fri"}, "at": "08:00", "time_zone": "America/Sao_Paulo"},
	}
}

func (s *stack) makeRoutine(cookie string, ws int64, title string) int64 {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodPost, s.routinesPath(ws, ""), routineBody(title))
	if code != http.StatusCreated {
		s.t.Fatalf("create routine %s = %d %v", title, code, body)
	}
	return id(body["id"])
}

func TestARoutineIsItsOwnersAloneOnEveryRoute(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	s.exec(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'o1', 'done')`, mine)

	code, got := s.browser(s.bob.cookie, http.MethodGet, one, nil)
	if code != http.StatusOK || got["title"] != "Morning" || got["notify"] != "agent" || got["next_run_at"] == nil || got["paused_at"] != nil {
		t.Fatalf("owner get = %d %v", code, got)
	}
	if last, _ := got["last_run"].(map[string]any); last == nil || last["state"] != "done" {
		t.Fatalf("last run = %v", got["last_run"])
	}

	for name, cookie := range map[string]string{"carol, a member": s.carol.cookie, "alice, an admin": s.alice.cookie} {
		s.refused(cookie, http.MethodGet, one, nil, http.StatusNotFound, "routine_not_found")
		s.refused(cookie, http.MethodGet, one+"/runs", nil, http.StatusNotFound, "routine_not_found")
		s.refused(cookie, http.MethodPatch, one, map[string]any{"title": "Taken"}, http.StatusNotFound, "routine_not_found")
		s.refused(cookie, http.MethodPatch, one, map[string]any{"paused": true}, http.StatusNotFound, "routine_not_found")
		s.refused(cookie, http.MethodDelete, one, nil, http.StatusNotFound, "routine_not_found")
		code, list := s.browser(cookie, http.MethodGet, s.routinesPath(s.one, ""), nil)
		if code != http.StatusOK || len(list["routines"].([]any)) != 0 {
			t.Errorf("%s lists %v", name, list)
		}
	}
	s.refused(s.alice.cookie, http.MethodGet, s.routinesPath(s.two, fmt.Sprintf("/%d", mine)), nil, http.StatusNotFound, "routine_not_found")
	s.refused(s.alice.cookie, http.MethodDelete, s.routinesPath(s.two, fmt.Sprintf("/%d", mine)), nil, http.StatusNotFound, "routine_not_found")
	s.refused(s.bob.cookie, http.MethodGet, s.routinesPath(s.two, ""), nil, http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.two, ""), routineBody("elsewhere"), http.StatusNotFound, "workspace_not_found")
	s.refused("", http.MethodGet, s.routinesPath(s.one, ""), nil, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.routinesPath(s.one, "/zero"), nil, http.StatusNotFound, "routine_not_found")
	s.refused(s.bob.cookie, http.MethodGet, s.routinesPath(s.one, "/0"), nil, http.StatusNotFound, "routine_not_found")

	if got := s.scalar(`SELECT count(*) FROM routines WHERE id = ? AND title = 'Morning' AND paused_at IS NULL`, mine); got != 1 {
		t.Fatal("another person's request changed the routine")
	}
}

func TestAnAccessTokenReachesNoRoutineRoute(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	for method, path := range map[string]string{http.MethodGet: s.routinesPath(s.one, ""), http.MethodPost: s.routinesPath(s.one, "")} {
		var body any
		if method == http.MethodPost {
			body = routineBody("by token")
		}
		if code, reply := s.api(token, method, path, body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Errorf("%s %s with a token = %d %v", method, path, code, reply)
		}
	}
	for method, path := range map[string]string{http.MethodGet: one, http.MethodPatch: one, http.MethodDelete: one, "GETRUNS": one + "/runs"} {
		m := method
		if m == "GETRUNS" {
			m = http.MethodGet
		}
		var body any
		if m == http.MethodPatch {
			body = map[string]any{"title": "Taken"}
		}
		if code, reply := s.api(token, m, path, body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Errorf("%s %s with a token = %d %v", m, path, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM routines`); got != 1 {
		t.Fatalf("%d routines after refused token requests", got)
	}
}

func TestRoutinesAreCreatedChangedPausedAndDeleted(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))

	code, body := s.browser(s.bob.cookie, http.MethodPatch, one, map[string]any{
		"title": "Evening", "paused": true, "notify": "on_error",
		"calendar": map[string]any{"at": "18:30", "time_zone": "UTC"},
	})
	if code != http.StatusOK || body["title"] != "Evening" || body["paused_at"] == nil || body["next_run_at"] != nil || body["notify"] != "on_error" {
		t.Fatalf("patch = %d %v", code, body)
	}
	code, body = s.browser(s.bob.cookie, http.MethodPatch, one, map[string]any{"paused": false})
	if code != http.StatusOK || body["paused_at"] != nil || body["next_run_at"] == nil {
		t.Fatalf("resume = %d %v", code, body)
	}
	code, list := s.browser(s.bob.cookie, http.MethodGet, s.routinesPath(s.one, ""), nil)
	if code != http.StatusOK || len(list["routines"].([]any)) != 1 {
		t.Fatalf("list = %d %v", code, list)
	}
	code, runs := s.browser(s.bob.cookie, http.MethodGet, one+"/runs", nil)
	if code != http.StatusOK || runs["runs"] == nil || len(runs["runs"].([]any)) != 0 {
		t.Fatalf("runs = %d %v", code, runs)
	}
	s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{}, http.StatusBadRequest, "bad_request")
	s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"owner_id": s.alice.id}, http.StatusBadRequest, "invalid_json")
	s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"model": map[string]any{"provider": "cli-claude", "model_id": "default"}}, http.StatusBadRequest, "routine_model_cli")
	s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"calendar": map[string]any{"at": "25:00", "time_zone": "UTC"}}, http.StatusBadRequest, "routine_calendar")
	s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), map[string]any{"title": "x"}, http.StatusBadRequest, "routine_prompt_length")
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, one, nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	s.refused(s.bob.cookie, http.MethodGet, one, nil, http.StatusNotFound, "routine_not_found")
}

func TestTheTwentyFirstRoutineIsRefusedWithItsCode(t *testing.T) {
	s := newRoutinesStack(t)
	for i := 0; i < routines.MaxPerPerson; i++ {
		s.makeRoutine(s.bob.cookie, s.one, fmt.Sprintf("R%d", i))
	}
	s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), routineBody("21st"), http.StatusConflict, "routine_limit")
	s.makeRoutine(s.carol.cookie, s.one, "Carol's first")
}

func TestARemovedOrDisabledMemberReachesNoRoutine(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	s.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, s.bob.id)
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, one, nil); code == http.StatusOK {
		t.Fatal("a disabled member read a routine")
	}
	s.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, s.bob.id)
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, one, nil); code != http.StatusOK {
		t.Fatalf("an enabled member = %d", code)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", s.one, s.bob.id), nil); code != http.StatusNoContent {
		t.Fatalf("remove member = %d %v", code, body)
	}
	if got := s.scalar(`SELECT count(*) FROM routines WHERE owner_id = ?`, s.bob.id); got != 0 {
		t.Fatalf("%d routines of a removed member", got)
	}
}
