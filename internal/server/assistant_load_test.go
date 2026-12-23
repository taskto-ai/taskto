package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/loadstats"
)

type loadAssistantStack struct {
	*stack
	measured  int
	onMeasure func()
}

func newLoadAssistantStack(t *testing.T) *loadAssistantStack {
	t.Helper()
	l := &loadAssistantStack{}
	load := loadstats.New(nil)
	load.SetSources(loadstats.Sources{
		AgentTurns: func(context.Context, time.Time) (loadstats.AgentTurns, error) {
			l.measured++
			if l.onMeasure != nil {
				l.onMeasure()
			}
			return loadstats.AgentTurns{Running: 3, Max: 5}, nil
		},
		Browsers: func(context.Context, time.Time) (loadstats.Browsers, error) {
			return loadstats.Browsers{}, errors.New("the worker is gone")
		},
	})
	l.stack = newStackDB(t, func(o *Options, _ *sql.DB) { o.Load = load })
	return l
}

func (l *loadAssistantStack) create(who person, ws int64, grant map[string]any) (int, map[string]any) {
	l.t.Helper()
	return l.browser(who.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]any{"name": "monitor", "assistant": grant})
}

func (l *loadAssistantStack) token(who person, ws int64, grant map[string]any) string {
	l.t.Helper()
	code, made := l.create(who, ws, grant)
	if code != http.StatusCreated {
		l.t.Fatalf("%d %v", code, made)
	}
	return made["token"].(string)
}

func (l *loadAssistantStack) refused(raw, who string) {
	l.t.Helper()
	before := l.measured
	_, refused, body := l.tool(raw, "read_server_load", map[string]any{})
	if !refused || !strings.Contains(body, "operator_only") || strings.Contains(body, "running") {
		l.t.Errorf("%s = %v %s, want operator_only", who, refused, body)
	}
	if l.measured != before {
		l.t.Errorf("%s was refused only after the server was measured", who)
	}
}

var loadGrant = map[string]any{"open": "blocked", "load": true}

func TestAnOperatorsAssistantReadsTheClosedLoadSummaryAndNoCapacityRoute(t *testing.T) {
	l := newLoadAssistantStack(t)
	raw := l.token(l.alice, l.one, loadGrant)
	checkAssistantTools(t, l.assistantSession(raw), map[string]bool{"read_server_load": true, "read_doc": false, "list_waiting_prompts": false, "list_skills": false})
	_, refused, body := l.tool(raw, "read_server_load", map[string]any{})
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); refused || err != nil {
		t.Fatalf("read_server_load = %v %s (%v)", refused, body, err)
	}
	want := []string{"at", "backup", "browsers", "cli_turns", "cpu_percent", "jobs_overdue", "load1", "memory_percent", "turns"}
	if fields := slices.Sorted(maps.Keys(got)); !slices.Equal(fields, want) {
		t.Fatalf("fields %v, want only %v", fields, want)
	}
	if turns := got["turns"].(map[string]any); turns["running"] != float64(3) || turns["max"] != float64(5) || len(turns) != 2 {
		t.Errorf("turns = %v", turns)
	}
	if v := got["browsers"]; v != nil {
		t.Errorf("browsers that can't be read = %v, want null", v)
	}
	for _, path := range []string{loadPath(l.one), capacityPath(l.one)} {
		if code, body := l.api(raw, http.MethodGet, path, nil); code != http.StatusForbidden || body["code"] != "token_refused" {
			t.Errorf("%s with the assistant's token = %d %v, want token_refused", path, code, body)
		}
	}
	if n := l.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_created' AND json_extract(details,'$.load')=1`); n != 1 {
		t.Errorf("the switch turned on is audited %d times", n)
	}
	for range 5 {
		if _, refused, body := l.tool(raw, "read_server_load", map[string]any{}); refused {
			t.Fatalf("a call within the limit = %s", body)
		}
	}
	if _, refused, body := l.tool(raw, "read_server_load", map[string]any{}); !refused || !strings.Contains(body, "try again in ") {
		t.Fatalf("a call past the limit = %v %s", refused, body)
	}
}

func TestOnlyTheOperatorInTheSetupWorkspaceTurnsTheLoadSwitchOn(t *testing.T) {
	l := newLoadAssistantStack(t)
	for _, admin := range []int64{l.alice.id, l.bob.id} {
		l.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin') ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin'`, l.two, admin)
	}
	for name, tc := range map[string]struct {
		who person
		ws  int64
	}{
		"a member of the setup workspace":   {l.bob, l.one},
		"an admin of another workspace":     {l.bob, l.two},
		"the operator in another workspace": {l.alice, l.two},
	} {
		if code, body := l.create(tc.who, tc.ws, loadGrant); code != http.StatusForbidden || body["code"] != "operator_only" {
			t.Errorf("%s created the token: %d %v", name, code, body)
		}
		code, made := l.create(tc.who, tc.ws, map[string]any{"open": "blocked"})
		if code != http.StatusCreated {
			t.Fatalf("%s: %d %v", name, code, made)
		}
		path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", tc.ws, id(made["id"]))
		patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": loadGrant}
		if code, body := l.browser(tc.who.cookie, http.MethodPatch, path, patch); code != http.StatusForbidden || body["code"] != "operator_only" {
			t.Errorf("%s changed the token: %d %v", name, code, body)
		}
		l.exec(`UPDATE access_tokens SET assistant = json_set(assistant, '$.load', json('true')) WHERE id = ?`, id(made["id"]))
		l.refused(made["token"].(string), name+", with the switch written into the stored grant")
	}
	if n := l.scalar(`SELECT count(*) FROM audit_events WHERE json_extract(details,'$.load') = 1`); n != 0 {
		t.Errorf("%d refused changes were audited", n)
	}
	every := map[string]any{"open": "automatic", "change": true, "files": true, "routines": true, "shared": true, "skills": true, "questions": true, "turn_files": true, "attach": true, "cli": "ask", "cli_accounts": true, "waiting": true, "load": false}
	checkAssistantTools(t, l.assistantSession(l.token(l.alice, l.one, every)), map[string]bool{"read_server_load": false, "list_skills": true})
	general, _ := l.newToken(l.alice.cookie, l.one, "client")
	checkAssistantTools(t, l.assistantSession(general), map[string]bool{"read_server_load": false})
}

func TestAnOperatorWhoIsDemotedLosesTheLoadAtTheNextCallAndDuringOne(t *testing.T) {
	l := newLoadAssistantStack(t)
	l.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, l.one, l.bob.id)
	demote := func() {
		l.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, l.one, l.bob.id)
	}
	raw := l.token(l.bob, l.one, loadGrant)
	l.onMeasure = demote
	if _, refused, body := l.tool(raw, "read_server_load", map[string]any{}); !refused || strings.Contains(body, "running") {
		t.Fatalf("demoted while the server was measured = %v %s", refused, body)
	}
	l.onMeasure = nil
	l.refused(raw, "a demoted operator")
}
