package server

import (
	"database/sql"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/serverkey"
)

func TestAssistantRoutineDecisions(t *testing.T) {
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		o.Routines = routines.New(db)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		o.Notifications, err = notifications.New(t.Context(), db, access.New(db, nil), notifications.Options{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		o.Tools = agenttools.New(agenttools.Options{DB: db, Routines: o.Routines, Policy: agentpolicy.New(db)})
		o.Tools.SetConversations(o.Conversations)
	})
	base := fmt.Sprintf("/api/workspaces/%d", s.one)
	code, made := s.browser(s.alice.cookie, "POST", base+"/tokens", map[string]any{"name": "planner", "assistant": map[string]any{"open": "automatic", "routines": true}})
	if code != 201 {
		t.Fatal(code)
	}
	raw := made["token"].(string)
	session := s.assistantSession(raw)
	checkAssistantTools(t, session, map[string]bool{"list_routines": true, "propose_routine": true, "run_routine": true, "activate_routine": true, "delete_routine": true, "pause_routine": true, "update_routine": true})
	r := s.toolOK(raw, "propose_routine", map[string]any{"notify": "always", "title": "Weekly", "prompt": "check the board", "calendar": map[string]any{"at": "08:00", "time_zone": "UTC"}})["routine"].(map[string]any)
	rid := id(r["id"])
	args := map[string]any{"routine_id": rid}
	if rows := s.toolOK(raw, "list_routines", map[string]any{})["routines"].([]any); len(rows) != 1 {
		t.Fatal(rows)
	}
	request := func(name string) int64 {
		out := s.toolOK(raw, name, args)
		if out["state"] != "pending" {
			t.Fatal(out)
		}
		return id(out["request_id"])
	}
	decide := func(request int64, accept bool, want int) {
		t.Helper()
		path := fmt.Sprintf("%s/assistant-routines/%d", base, request)
		body := map[string]any{"accept": accept}
		if code, _ := s.api(raw, "POST", path, body); code != 403 {
			t.Fatal(code)
		}
		if code, _ := s.browser(s.bob.cookie, "POST", path, body); code != 404 {
			t.Fatal(code)
		}
		if code, out := s.browser(s.alice.cookie, "POST", path, body); code != want {
			t.Fatalf("%d %v, want %d", code, out, want)
		}
	}
	stale := request("activate_routine")
	s.toolOK(raw, "update_routine", map[string]any{"routine_id": rid, "prompt": "new prompt", "once_on": "2099-01-02"})
	decide(stale, true, 409)
	enable := request("activate_routine")
	code, list := s.browser(s.alice.cookie, "GET", base+"/notifications", nil)
	if code != 200 {
		t.Fatal(code, list)
	}
	params := list["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if params["prompt"] != "new prompt" || params["once_on"] != "2099-01-02" {
		t.Fatal(code, list)
	}
	if s.scalar("SELECT paused_at IS NULL FROM routines WHERE id=?", rid) != 0 {
		t.Fatal("ran without consent")
	}
	decide(enable, true, 204)
	decide(enable, true, 404)
	if s.scalar("SELECT paused_at IS NULL FROM routines WHERE id=?", rid) != 1 {
		t.Fatal("did not activate")
	}
	s.toolOK(raw, "pause_routine", args)
	run := request("run_routine")
	if s.scalar("SELECT count(*) FROM routine_runs") != 0 {
		t.Fatal("ran early")
	}
	decide(run, true, 204)
	if s.scalar("SELECT count(*) FROM routine_runs") != 1 {
		t.Fatal("run not scheduled")
	}
	decide(request("delete_routine"), false, 204)
	if s.scalar("SELECT count(*) FROM routines") != 1 {
		t.Fatal("declined deletion")
	}
	decide(request("delete_routine"), true, 204)
	if s.scalar("SELECT count(*) FROM routines") != 0 {
		t.Fatal("still exists")
	}
	if s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided'") != 4 {
		t.Fatal("decision audit")
	}
}
