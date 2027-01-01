package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/routines"
)

func TestOnlyTheOwnersBrowserReviewsAndContinuesARun(t *testing.T) {
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		o.Routines = routines.New(d)
		o.Routines.SetPolicy(agentpolicy.New(d))
		o.Routines.SetLoginCheck(cliaccounts.RoutineLogin)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
	})
	s.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,'claude',1,'connected','claude.ai')", s.bob.id)
	body := routineBody("Nightly")
	body["model"] = map[string]any{"provider": "cli-claude", "model_id": "default", "account": fmt.Sprintf("claude.%d", s.scalar("SELECT generation FROM cli_accounts WHERE user_id=?", s.bob.id))}
	code, routine := s.browser(s.bob.cookie, http.MethodPost, s.routinesPath(s.one, ""), body)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, routine)
	}
	chat := s.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9100, 'Nightly') RETURNING id`, s.one, s.bob.id)
	s.exec(`INSERT INTO routine_runs (routine_id, conversation_id, occurrence, state, error_code, acceptance, asked, started_at, finished_at)
		VALUES (?, ?, 'now', 'failed', 'routine_approval_expired', 'accepted', '{"attempt":1,"questions":[{"tool":"Bash","kind":"command","input":"make deploy"}]}',
			strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'))`, id(routine["id"]), chat)
	run := s.scalar("SELECT id FROM routine_runs")
	path := s.routinesPath(s.one, fmt.Sprintf("/%d/runs/%d", id(routine["id"]), run))
	attempt := map[string]any{"if_attempt": 1}

	code, review := s.browser(s.bob.cookie, http.MethodGet, path+"/review", nil)
	asked, _ := review["asked"].([]any)
	if code != http.StatusOK || len(asked) != 1 || asked[0].(map[string]any)["input"] != "make deploy" {
		t.Fatalf("review = %d %v", code, review)
	}
	if refusal, _ := review["refusal"].(map[string]any); refusal["code"] != "routine_continue_changed" {
		t.Fatalf("refusal = %v", review["refusal"])
	}
	_, list := s.browser(s.bob.cookie, http.MethodGet, s.routinesPath(s.one, fmt.Sprintf("/%d/runs", id(routine["id"]))), nil)
	if shown := list["runs"].([]any)[0].(map[string]any); shown["asked"] != nil {
		t.Fatalf("the list tells what was asked: %v", shown)
	}

	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	for name, who := range map[string]string{"an admin": s.alice.cookie, "another member": s.carol.cookie} {
		t.Run(name, func(t *testing.T) {
			s.refused(who, http.MethodGet, path+"/review", nil, http.StatusNotFound, "routine_not_found")
			s.refused(who, http.MethodPost, path+"/continue", attempt, http.StatusNotFound, "routine_not_found")
			s.refused(who, http.MethodPost, path+"/continue", map[string]any{"wrong": true}, http.StatusNotFound, "routine_not_found")
		})
	}
	for method, at := range map[string]string{http.MethodGet: "/review", http.MethodPost: "/continue"} {
		var sent any
		if method == http.MethodPost {
			sent = attempt
		}
		if code, reply := s.api(token, method, path+at, sent); code != http.StatusNotFound && code != http.StatusForbidden {
			t.Fatalf("a token's %s = %d %v", at, code, reply)
		}
		if code, reply := s.browser("", method, path+at, sent); code != http.StatusUnauthorized {
			t.Fatalf("%s with no session = %d %v", at, code, reply)
		}
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path+"/continue", map[string]any{"wrong": true}); code != http.StatusBadRequest {
		t.Fatalf("an unknown field = %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path+"/continue", attempt); code < 400 {
		t.Fatalf("a run whose acceptance ended was continued: %d", code)
	}
	if n := s.scalar("SELECT count(*) FROM routine_runs WHERE state = 'failed' AND continued = '[]'"); n != 1 {
		t.Fatal("a refused request changed the run")
	}
	if n := s.scalar("SELECT count(*) FROM audit_events WHERE action = 'routine_run_continued'"); n != 0 {
		t.Fatalf("%d events for refused requests", n)
	}
}
