package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliaccounts"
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
	s.rawRefused(s.bob.cookie, http.MethodGet, one, "", http.StatusNotFound, "workspace_not_found")
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, "{", http.StatusNotFound, "workspace_not_found")
}

func (s *stack) rawBrowser(cookie, method, path, raw string) (int, map[string]any) {
	s.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	sameOrigin(cookie)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec.Code, decode(rec)
}

func (s *stack) rawRefused(cookie, method, path, raw string, status int, code string) {
	s.t.Helper()
	got, reply := s.rawBrowser(cookie, method, path, raw)
	if got != status || reply["code"] != code {
		s.t.Errorf("%s %s with %q = %d %v, want %d %s", method, path, raw, got, reply, status, code)
	}
}

type countingBody struct {
	reads int
	rest  *strings.Reader
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.reads++
	return b.rest.Read(p)
}

func TestARefusedPatchNeverReadsItsBody(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	for _, path := range []string{s.routinesPath(s.one, fmt.Sprintf("/%d", mine)), s.routinesPath(s.one, "/999999")} {
		body := &countingBody{rest: strings.NewReader(`{"title": "Taken"}`)}
		r := httptest.NewRequest(http.MethodPatch, path, body)
		r.Header.Set("Content-Type", "application/json")
		sameOrigin(s.carol.cookie)(r)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound || body.reads != 0 {
			t.Fatalf("%s: status %d after %d reads of the body", path, rec.Code, body.reads)
		}
	}
}

func TestANonOwnerGetsTheSameNotFoundBeforeAnyBodyIsRead(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	bodies := []string{
		"", "{}", "{", "[]", "null", `{"owner_id": 1}`, `{"title": ""}`, `{"paused": "yes"}`,
		`{"calendar": {"at": "25:00", "time_zone": "UTC"}}`, `{"model": {"provider": "cli-claude", "model_id": "default"}}`,
		`{"paused": true}`, `{"paused": false}`, `{"title": "Taken"} {"title": "Again"}`,
	}
	missing := s.routinesPath(s.one, "/999999")
	for name, cookie := range map[string]string{"carol, a member": s.carol.cookie, "alice, an admin": s.alice.cookie} {
		for _, raw := range bodies {
			for _, path := range []string{one, missing, s.routinesPath(s.one, "/zero")} {
				s.rawRefused(cookie, http.MethodPatch, path, raw, http.StatusNotFound, "routine_not_found")
				s.rawRefused(cookie, http.MethodPost, path+"/run", raw, http.StatusNotFound, "routine_not_found")
			}
			s.rawRefused(cookie, http.MethodDelete, one, raw, http.StatusNotFound, "routine_not_found")
			s.rawRefused(cookie, http.MethodGet, one+"/runs", raw, http.StatusNotFound, "routine_not_found")
		}
		if t.Failed() {
			t.Fatalf("%s got something other than routine_not_found", name)
		}
	}
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, "{}", http.StatusBadRequest, "bad_request")
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, "null", http.StatusBadRequest, "invalid_json")
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, "[]", http.StatusBadRequest, "invalid_json")
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, "", http.StatusBadRequest, "invalid_json")
	s.rawRefused(s.bob.cookie, http.MethodPatch, one, `{"owner_id": 1}`, http.StatusBadRequest, "invalid_json")
	if got := s.scalar(`SELECT count(*) FROM routines WHERE id = ? AND title = 'Morning' AND paused_at IS NULL`, mine); got != 1 {
		t.Fatal("a refused request changed the routine")
	}
}

func TestATitleOrPromptWithAControlCharacterIsRefusedNotAnInternalError(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	for _, bad := range []string{"\x00text", "te\x00xt", "text\x00", "te\x07xt", "te\x1bxt"} {
		titled := routineBody("x")
		titled["title"] = bad
		s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), titled, http.StatusBadRequest, "routine_title_length")
		prompted := routineBody("x")
		prompted["prompt"] = bad
		s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), prompted, http.StatusBadRequest, "routine_prompt_length")
		s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"title": bad}, http.StatusBadRequest, "routine_title_length")
		s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"prompt": bad}, http.StatusBadRequest, "routine_prompt_length")
	}
	for _, edge := range []string{"\tMorning", "\u0085Morning", "Morning\r\n", " Morning\n"} {
		titled := routineBody("x")
		titled["title"] = edge
		s.refused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), titled, http.StatusBadRequest, "routine_title_length")
		s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"title": edge}, http.StatusBadRequest, "routine_title_length")
	}
	multiline := routineBody("Lines")
	multiline["prompt"] = "First line\r\n\tSecond line\n"
	if code, body := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), multiline); code != http.StatusCreated {
		t.Fatalf("a prompt with line breaks and tabs = %d %v", code, body)
	}
	if got := s.scalar(`SELECT count(*) FROM routines WHERE owner_id = ?`, s.bob.id); got != 2 {
		t.Fatalf("%d routines stored", got)
	}
}

func emojiJSON(n int, escaped bool) string {
	if escaped {
		return strings.Repeat(`\ud83d\ude00`, n)
	}
	return strings.Repeat("\U0001F600", n)
}

func routineJSON(prompt string) string {
	return `{"title":"Emoji","prompt":"` + prompt + `","notify":"agent","calendar":{"days":["mon"],"at":"08:00","time_zone":"UTC"}}`
}

func TestAPromptAtTheLimitFitsTheBodyInAnyJSONEncoding(t *testing.T) {
	s := newRoutinesStack(t)
	for name, escaped := range map[string]bool{"literal": false, "escaped surrogate pairs": true} {
		raw := routineJSON(emojiJSON(routines.MaxPrompt, escaped))
		code, body := s.rawBrowser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), raw)
		if code != http.StatusCreated {
			t.Fatalf("%s create (%d bytes) = %d %v", name, len(raw), code, body)
		}
		patch := `{"prompt":"` + emojiJSON(routines.MaxPrompt, escaped) + `"}`
		one := s.routinesPath(s.one, fmt.Sprintf("/%d", id(body["id"])))
		if code, body := s.rawBrowser(s.bob.cookie, http.MethodPatch, one, patch); code != http.StatusOK {
			t.Fatalf("%s patch (%d bytes) = %d %v", name, len(patch), code, body)
		}
		s.rawRefused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), routineJSON(emojiJSON(routines.MaxPrompt+1, escaped)), http.StatusBadRequest, "routine_prompt_length")
	}
	if got := s.scalar(`SELECT count(*) FROM routines WHERE length(prompt) = ?`, routines.MaxPrompt); got != 2 {
		t.Fatalf("%d routines with a prompt at the limit", got)
	}
	huge := routineJSON(strings.Repeat("a", 300<<10))
	s.rawRefused(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), huge, http.StatusBadRequest, "invalid_json")
}

func TestTurningARoutineOnNamesTheVersionThePersonSaw(t *testing.T) {
	s := newRoutinesStack(t)
	mine := s.makeRoutine(s.bob.cookie, s.one, "Morning")
	one := s.routinesPath(s.one, fmt.Sprintf("/%d", mine))
	code, body := s.browser(s.bob.cookie, http.MethodPatch, one, map[string]any{"paused": true})
	if code != http.StatusOK {
		t.Fatalf("pause = %d %v", code, body)
	}

	s.refused(s.bob.cookie, http.MethodPatch, one, map[string]any{"paused": false, "if_version": 0}, http.StatusConflict, "routine_changed")
	code, body = s.browser(s.bob.cookie, http.MethodGet, one, nil)
	if code != http.StatusOK || body["paused_at"] == nil {
		t.Fatalf("after the refusal = %d %v, want still paused", code, body)
	}
	code, body = s.browser(s.bob.cookie, http.MethodPatch, one, map[string]any{"paused": false, "if_version": body["version"]})
	if code != http.StatusOK || body["paused_at"] != nil {
		t.Fatalf("turn on = %d %v", code, body)
	}
	s.refused(s.alice.cookie, http.MethodPatch, one, map[string]any{"paused": false, "if_version": 0}, http.StatusNotFound, "routine_not_found")
}

func TestRoutineDatesRoundTripAndCanBeClearedOnlyByTheOwner(t *testing.T) {
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		o.Routines = routines.New(d).WithClock(func() time.Time { return time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC) })
	})
	body := routineBody("Report")
	body["calendar"] = map[string]any{"at": "09:00", "time_zone": "America/Toronto"}
	body["once_on"] = "2027-01-08"
	code, made := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body)
	if code != 201 || made["once_on"] != body["once_on"] || made["next_run_at"] != "2027-01-08T14:00:00.000Z" {
		t.Fatal(code, made)
	}
	path := s.routinesPath(s.one, fmt.Sprintf("/%d", id(made["id"])))
	change := map[string]any{"once_on": "", "end_date": "2027-01-04"}
	s.refused(s.alice.cookie, http.MethodPatch, path, change, 404, "routine_not_found")
	s.refused(s.bob.cookie, http.MethodPatch, path, map[string]any{"end_date": "2027-01-04"}, 400, "routine_calendar")
	s.refused(s.bob.cookie, http.MethodPatch, path, map[string]any{"once_on": "2026-12-30"}, 400, "routine_ended")
	code, updated := s.browser(s.bob.cookie, http.MethodPatch, path, change)
	if code != 200 || updated["end_date"] != change["end_date"] || updated["once_on"] != nil || updated["next_run_at"] != "2027-01-01T14:00:00.000Z" {
		t.Fatal(code, updated)
	}
	code, list := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/admin/routines", s.one), nil)
	if code != 200 || list["routines"].([]any)[0].(map[string]any)["end_date"] != change["end_date"] {
		t.Fatal(code, list)
	}
}

func TestRoutineAcceptanceTracksDateOnlyEdits(t *testing.T) {
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		o.Routines = routines.New(d).WithClock(func() time.Time { return time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC) })
		o.Routines.SetPolicy(agentpolicy.New(d))
		o.Routines.SetLoginCheck(cliaccounts.RoutineLogin)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
	})
	s.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,'claude',1,'connected','claude.ai')", s.bob.id)
	account := fmt.Sprintf("claude.%d", s.scalar("SELECT generation FROM cli_accounts WHERE user_id=?", s.bob.id))
	model := map[string]any{"provider": "cli-claude", "model_id": "default", "account": account}
	for _, field := range []string{"once_on", "end_date"} {
		t.Run(field, func(t *testing.T) {
			body := routineBody("Report")
			body["calendar"] = map[string]any{"at": "09:00", "time_zone": "UTC"}
			body["model"] = model
			body[field] = "2027-01-08"
			code, draft := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body)
			if code != 201 || draft[field] != body[field] || draft["paused_at"] == nil {
				t.Fatal(code, draft)
			}
			path := s.routinesPath(s.one, fmt.Sprintf("/%d", id(draft["id"])))
			accept := path + "/accept-coding-agent"
			review := func(r map[string]any) map[string]any {
				return map[string]any{"if_version": r["version"], "model": model}
			}
			code, accepted := s.browser(s.bob.cookie, http.MethodPost, accept, review(draft))
			if code != 200 || accepted["accepted_at"] == nil {
				t.Fatal(code, accepted)
			}
			code, same := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{field: body[field], "notify": "always"})
			if code != 200 || same["accepted_at"] != accepted["accepted_at"] || same["paused_at"] == nil {
				t.Fatalf("unchanged schedule = %d %v", code, same)
			}
			s.refused(s.bob.cookie, http.MethodPatch, path, map[string]any{field: "2027-01-09", "paused": false}, 409, "routine_acceptance_required")
			code, changed := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{field: "2027-01-09"})
			if code != 200 || changed[field] != "2027-01-09" || changed["accepted_at"] != nil || changed["paused_at"] == nil {
				t.Fatalf("changed date = %d %v", code, changed)
			}
			s.refused(s.bob.cookie, http.MethodPost, accept, review(same), 409, "routine_changed")
			s.refused(s.bob.cookie, http.MethodPost, path+"/run", map[string]any{}, 409, "routine_acceptance_required")
			code, renewed := s.browser(s.bob.cookie, http.MethodPost, accept, review(changed))
			if code != 200 || renewed["accepted_at"] == nil || renewed["paused_at"] == nil || renewed["next_run_at"] != nil {
				t.Fatalf("new acceptance = %d %v", code, renewed)
			}
			if code, run := s.browser(s.bob.cookie, http.MethodPost, path+"/run", map[string]any{}); code != http.StatusAccepted || run["state"] != "starting" {
				t.Fatalf("run once accepted = %d %v", code, run)
			}
		})
	}
}
