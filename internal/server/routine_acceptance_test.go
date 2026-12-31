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

func TestRoutineAcceptanceIsTheOwnersBrowserDecisionAboutOneVersionAndLogin(t *testing.T) {
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		o.Routines = routines.New(d)
		o.Routines.SetPolicy(agentpolicy.New(d))
		o.Routines.SetLoginCheck(cliaccounts.RoutineLogin)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
	})
	s.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,'claude',1,'connected','claude.ai')", s.bob.id)
	model := func() map[string]any {
		return map[string]any{"provider": "cli-claude", "model_id": "default", "account": fmt.Sprintf("claude.%d", s.scalar("SELECT generation FROM cli_accounts WHERE user_id=?", s.bob.id))}
	}
	body := routineBody("Daily")
	body["model"] = model()
	base := s.routinesPath(s.one, "")
	code, draft := s.browser(s.bob.cookie, http.MethodPost, base, body)
	if code != 201 || draft["paused_at"] == nil || draft["accepted_at"] != nil {
		t.Fatalf("create = %d %v", code, draft)
	}
	path := fmt.Sprintf("%s/%d", base, id(draft["id"]))
	accept := path + "/accept-coding-agent"
	decision := func(r map[string]any) map[string]any {
		return map[string]any{"if_version": r["version"], "model": r["model"]}
	}
	post := func(r map[string]any) map[string]any {
		t.Helper()
		code, got := s.browser(s.bob.cookie, http.MethodPost, accept, decision(r))
		if code != 200 || got["accepted_at"] == nil || got["paused_at"] == nil {
			t.Fatalf("accept = %d %v", code, got)
		}
		return got
	}
	s.refused(s.alice.cookie, http.MethodPost, accept, decision(draft), 404, "routine_not_found")
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodPost, accept, decision(draft)); code != 403 || reply["code"] != "token_refused" {
		t.Fatalf("token = %d %v", code, reply)
	}
	s.refused(s.bob.cookie, http.MethodPost, path+"/run", map[string]any{}, 409, "routine_acceptance_required")
	s.refused(s.bob.cookie, http.MethodPatch, path, map[string]any{"paused": false}, 409, "routine_acceptance_required")
	mismatch := decision(draft)
	mismatch["model"] = map[string]any{"provider": "cli-claude", "model_id": "opus", "account": model()["account"]}
	s.refused(s.bob.cookie, http.MethodPost, accept, mismatch, 409, "routine_changed")
	s.exec("CREATE TRIGGER refuse_accept BEFORE INSERT ON audit_events WHEN NEW.action='routine_coding_accepted' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END")
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, accept, decision(draft)); code != 500 {
		t.Fatalf("audit failure = %d", code)
	}
	if s.scalar("SELECT count(*) FROM routines WHERE accepted_at IS NOT NULL") != 0 {
		t.Fatal("acceptance survived audit failure")
	}
	s.exec("DROP TRIGGER refuse_accept")
	accepted := post(draft)
	if s.scalar("SELECT count(*) FROM audit_events WHERE action='routine_coding_accepted' AND actor_id=? AND target_id=? AND json_extract(details,'$.version')=?", s.bob.id, id(draft["id"]), id(draft["version"])) != 1 {
		t.Fatal("missing owner audit")
	}
	for _, edit := range []map[string]any{
		{"prompt": "A different task"},
		{"calendar": map[string]any{"days": []string{"mon"}, "at": "11:00", "time_zone": "UTC"}},
		{"model": map[string]any{"provider": "cli-claude", "model_id": "opus", "account": model()["account"]}},
	} {
		code, changed := s.browser(s.bob.cookie, http.MethodPatch, path, edit)
		if code != 200 || changed["accepted_at"] != nil {
			t.Fatalf("edit = %d %v", code, changed)
		}
		s.refused(s.bob.cookie, http.MethodPost, accept, decision(accepted), 409, "routine_changed")
		accepted = post(changed)
	}
	s.exec("UPDATE cli_accounts SET wait_login=wait_login+1 WHERE user_id=?", s.bob.id)
	s.refused(s.bob.cookie, http.MethodPost, accept, decision(accepted), 409, "routine_changed")
	_, fresh := s.browser(s.bob.cookie, http.MethodGet, path, nil)
	if fresh["accepted_at"] != nil {
		t.Fatal("relogin retained consent")
	}
	post(fresh)
	s.exec("INSERT INTO nodes (user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) VALUES (?,'id',randomblob(16),'laptop','linux','1','a','p',9999999999999,1)", s.bob.id)
	s.exec("UPDATE cli_accounts SET node_id=(SELECT id FROM nodes WHERE user_id=?) WHERE user_id=?", s.bob.id, s.bob.id)
	if s.scalar("SELECT count(*) FROM routines WHERE accepted_at IS NOT NULL") != 0 {
		t.Fatal("move retained consent")
	}
	body["model"] = model()
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, base, body); code < 400 || code >= 500 {
		t.Fatalf("computer login = %d", code)
	}
	s.exec("INSERT INTO cli_shared_accounts (workspace_id,cli,label,base_url) VALUES (?,'claude','shared','https://example.org')", s.one)
	s.exec("DELETE FROM cli_accounts WHERE user_id=?", s.bob.id)
	s.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,shared_account_id) VALUES (?,'claude',1,'connected',(SELECT id FROM cli_shared_accounts WHERE workspace_id=?))", s.bob.id, s.one)
	body["model"] = model()
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, base, body); code < 400 || code >= 500 {
		t.Fatalf("shared login = %d", code)
	}
}

func TestTheCodingAgentsOfARoutineAreTheCallersOwnInABrowserSession(t *testing.T) {
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		o.Routines = routines.New(d)
		o.Routines.SetPolicy(agentpolicy.New(d))
		o.Routines.SetLoginCheck(cliaccounts.RoutineLogin)
		o.Routines.SetCodingLogins(cliaccounts.New(d, cliaccounts.Container, nil).RoutineAccounts, cliaccounts.ModelsOf)
	})
	s.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method,label) VALUES (?,'claude',1,'connected','claude.ai','Mine')", s.bob.id)
	path := s.routinesPath(s.one, "/coding-agents")
	claude := func(cookie string) map[string]any {
		t.Helper()
		code, got := s.browser(cookie, http.MethodGet, path, nil)
		if code != 200 {
			t.Fatalf("agents = %d %v", code, got)
		}
		return got["agents"].([]any)[0].(map[string]any)
	}
	mine := claude(s.bob.cookie)
	if accounts := mine["accounts"].([]any); mine["state"] != "ready" || len(accounts) != 1 || accounts[0].(map[string]any)["label"] != "Mine" {
		t.Fatalf("bob's = %v", mine)
	}
	if other := claude(s.alice.cookie); other["state"] != "not_connected" || len(other["accounts"].([]any)) != 0 {
		t.Fatalf("alice sees %v", other)
	}
	token, _ := s.newToken(s.bob.cookie, s.one, "agent")
	if code, reply := s.api(token, http.MethodGet, path, nil); code != 403 || reply["code"] != "token_refused" {
		t.Fatalf("token = %d %v", code, reply)
	}
	base := s.routinesPath(s.one, "")
	if code, reply := s.api(token, http.MethodPatch, base+"/1", map[string]any{"model": map[string]any{"provider": "cli-claude", "model_id": "default", "account": "claude.1"}}); code != 403 || reply["code"] != "token_refused" {
		t.Fatalf("a token chose an account = %d %v", code, reply)
	}
	s.exec("INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (?, 'shared')", s.one)
	if shared := claude(s.bob.cookie); shared["state"] != "shared_only" || len(shared["accounts"].([]any)) != 0 {
		t.Fatalf("shared accounts only = %v", shared)
	}
}
