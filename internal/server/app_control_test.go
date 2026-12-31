package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/appwindows"
	"taskto.ai/taskto/internal/audit"
)

var controlTools = []string{"open_in_app", "run_app_command", "update_my_settings", "update_workspace_settings"}

func (s *stack) listedTools(token string) string {
	s.t.Helper()
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	bearer(token)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		s.t.Fatalf("tools/list: %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (s *stack) controlToken(p person, name string) string {
	s.t.Helper()
	code, made := s.browser(p.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": name, "app_control": true})
	if code != http.StatusCreated || made["app_control"] != true {
		s.t.Fatalf("a token with the switch = %d %v", code, made)
	}
	return made["token"].(string)
}

func (l *liveStack) windowsPath(workspace int64) string {
	return fmt.Sprintf("%s/api/workspaces/%d/app-windows/live", l.base, workspace)
}

func TestATokensAppControlIsOffByDefaultAndOnlyAPlainTokenHoldsIt(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	create := func(req map[string]any) (int, map[string]any) {
		t.Helper()
		return s.browser(s.alice.cookie, http.MethodPost, base, req)
	}
	for name, want := range map[string]map[string]any{
		"default": {"name": "default"},
		"off":     {"name": "off", "app_control": false},
		"on":      {"name": "on", "app_control": true},
	} {
		code, made := create(want)
		on := want["app_control"] == true
		if code != http.StatusCreated || made["app_control"] != on {
			t.Fatalf("%s: create = %d %v", name, code, made)
		}
		if s.scalar(`SELECT app_control FROM access_tokens WHERE id = ?`, id(made["id"])) != map[bool]int64{true: 1, false: 0}[on] {
			t.Fatalf("%s: the stored app_control differs from the reply", name)
		}
		rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: audit.AccessTokenCreated, Workspace: s.one})
		if err != nil || len(rows) == 0 || rows[0].Details["app_control"] != on || *rows[0].TargetID != id(made["id"]) {
			t.Fatalf("%s: audit = %+v %v", name, rows, err)
		}
	}
	before := s.scalar(`SELECT count(*) FROM access_tokens`)
	for name, req := range map[string]map[string]any{
		"audit:read":   {"name": "siem", "audit_read": true, "app_control": true},
		"an assistant": {"name": "chat", "assistant": map[string]any{"open": "ask"}, "app_control": true},
	} {
		if code, body := create(req); code != http.StatusBadRequest {
			t.Fatalf("%s with the switch: %d %v", name, code, body)
		}
	}
	if s.scalar(`SELECT count(*) FROM access_tokens`) != before {
		t.Fatal("a refused token was made")
	}
	for name, req := range map[string]map[string]any{
		"audit:read":   {"name": "siem", "audit_read": true},
		"an assistant": {"name": "chat", "assistant": map[string]any{"open": "ask"}},
	} {
		code, made := create(req)
		if code != http.StatusCreated {
			t.Fatalf("%s token = %d %v", name, code, made)
		}
		if _, err := s.db.Exec(`UPDATE access_tokens SET app_control = 1 WHERE id = ?`, id(made["id"])); err == nil {
			t.Fatalf("the database let the %s token hold the switch", name)
		}
		if s.scalar(`SELECT app_control FROM access_tokens WHERE id = ?`, id(made["id"])) != 0 {
			t.Fatalf("the %s token holds the switch", name)
		}
	}
}

func TestOnlyTheOwnerTurnsATokensAppControlOnAndItGatesTheToolsOverMCP(t *testing.T) {
	s := newStack(t)
	raw, made := s.newToken(s.alice.cookie, s.one, "client")
	tokenID := id(made["id"])
	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, tokenID)
	on := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": false, "app_control": true}
	changes := func() int64 {
		return s.scalar(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.AccessTokenScopeChanged)
	}
	listed := func() int {
		n, text := 0, s.listedTools(raw)
		for _, name := range controlTools {
			if strings.Contains(text, `"`+name+`"`) {
				n++
			}
		}
		return n
	}
	if listed() != 0 {
		t.Fatal("a token without the switch is offered the control tools")
	}
	for _, name := range []string{"app_guide", "list_app_screens", "show_settings"} {
		if !strings.Contains(s.listedTools(raw), `"`+name+`"`) {
			t.Fatalf("a plain token isn't offered %s", name)
		}
	}
	for name, args := range map[string]map[string]any{
		"open_in_app":               {"screen": "boards"},
		"run_app_command":           {"command": "theme_dark"},
		"update_my_settings":        {"locale": "pt-BR"},
		"update_workspace_settings": {"name": "Renamed", "current_name": "One"},
	} {
		if _, refused, text := s.tool(raw, name, args); !refused || !strings.Contains(text, "token_app_control_off") {
			t.Fatalf("%s without the switch: refused %v, %s", name, refused, text)
		}
	}
	if s.scalar(`SELECT count(*) FROM users WHERE id = ? AND locale = ''`, s.alice.id) != 1 || s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'One'`, s.one) != 1 {
		t.Fatal("a refused call changed a setting")
	}

	if code, _ := s.api(raw, http.MethodPatch, path, on); code != http.StatusForbidden {
		t.Fatalf("the token turning its own switch on = %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, path, on); code != http.StatusNotFound {
		t.Fatalf("another member's change = %d", code)
	}
	withAssistant := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": false, "app_control": true, "assistant": map[string]any{"open": "ask"}}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, withAssistant); code != http.StatusBadRequest {
		t.Fatalf("an assistant with the switch = %d", code)
	}
	if changes() != 0 || listed() != 0 {
		t.Fatal("a refused change was recorded or applied")
	}

	s.refused(s.alice.cookie, http.MethodPatch, path, on, http.StatusForbidden, "access_reauth_required")
	if changes() != 0 || listed() != 0 {
		t.Fatal("a change with no password was recorded or applied")
	}
	on["password"] = fakePassword
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, on); code != http.StatusNoContent {
		t.Fatalf("turning the switch on = %d %v", code, body)
	}
	if listed() != len(controlTools) {
		t.Fatalf("with the switch on, %d of the control tools are listed", listed())
	}
	rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: audit.AccessTokenScopeChanged, Workspace: s.one})
	if err != nil || len(rows) != 1 || rows[0].Details["app_control"] != true || *rows[0].ActorID != s.alice.id || *rows[0].TargetID != tokenID {
		t.Fatalf("audit = %+v %v", rows, err)
	}
	mine := s.toolOK(raw, "update_my_settings", map[string]any{"locale": "pt-BR"})["mine"].(map[string]any)
	if mine["locale"] != "pt-BR" || s.scalar(`SELECT count(*) FROM users WHERE locale = 'pt-BR'`) != 1 {
		t.Fatalf("mine = %v", mine)
	}
}

func TestOnlyAnAdminsTokenChangesTheWorkspaceAndTheChangeIsTheAdminsInTheAuditLog(t *testing.T) {
	s := newStack(t)
	member, admin := s.controlToken(s.bob, "bob's"), s.controlToken(s.alice, "alice's")
	change := map[string]any{"name": "Acme", "current_name": "One", "public_links": "on", "upload_secret_scan": "warn"}
	events := func() int64 {
		return s.scalar(`SELECT count(*) FROM audit_events WHERE action IN (?, ?)`, audit.WorkspaceUpdated, "upload_scan_changed")
	}
	if _, refused, text := s.tool(member, "update_workspace_settings", change); !refused || !strings.Contains(text, "admin_only") {
		t.Fatalf("a member's token: refused %v, %s", refused, text)
	}
	if events() != 0 || s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'One' AND public_links = 'off'`, s.one) != 1 {
		t.Fatal("a member's refused change was applied or audited")
	}
	stale := map[string]any{"name": "Acme", "current_name": "Before", "public_links": "on", "upload_secret_scan": "warn"}
	if _, refused, text := s.tool(admin, "update_workspace_settings", stale); !refused || !strings.Contains(text, "workspace_name_changed") {
		t.Fatalf("a rename from a name the workspace no longer has: refused %v, %s", refused, text)
	}
	if events() != 0 || s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'One' AND public_links = 'off' AND upload_secret_scan = 'off'`, s.one) != 1 {
		t.Fatal("a rename from a stale name was applied in part or audited")
	}
	workspace := s.toolOK(admin, "update_workspace_settings", change)["workspace"].(map[string]any)
	if workspace["name"] != "Acme" || workspace["public_links"] != "on" || workspace["upload_secret_scan"] != "warn" {
		t.Fatalf("workspace = %v", workspace)
	}
	if events() != 2 || s.scalar(`SELECT count(*) FROM audit_events WHERE action IN (?, ?) AND actor_id = ? AND workspace_id = ?`,
		audit.WorkspaceUpdated, "upload_scan_changed", s.alice.id, s.one) != 2 {
		t.Fatal("the changes aren't in the workspace's audit log as the admin's")
	}
	if s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND name = 'Two' AND public_links = 'off'`, s.two) != 1 {
		t.Fatal("another workspace changed")
	}
	shown := s.toolOK(member, "show_settings", map[string]any{})
	if shown["may_change_workspace"] != false || shown["workspace"].(map[string]any)["name"] != "Acme" {
		t.Fatalf("a member's show_settings = %v", shown)
	}
	screens, _ := json.Marshal(s.toolOK(member, "list_app_screens", map[string]any{}))
	if strings.Contains(string(screens), `"admin/members"`) || !strings.Contains(string(screens), `"settings/tokens"`) {
		t.Fatalf("a member's screens = %s", screens)
	}
}

func TestAnAgentOpensATabOnlyInItsOwnPersonsWindowsOfThatWorkspace(t *testing.T) {
	l := newLiveStack(t)
	alice := l.connectTo(l.alice.cookie, l.windowsPath(l.one))
	bob := l.connectTo(l.bob.cookie, l.windowsPath(l.one))
	elsewhere := l.connectTo(l.alice.cookie, l.windowsPath(l.two))

	raw := l.controlToken(l.alice, "alice's")
	opened := l.toolOK(raw, "open_in_app", map[string]any{"screen": "settings/tokens"})
	want := fmt.Sprintf("/w/%d/settings/tokens", l.one)
	if opened["path"] != want || opened["windows"] != float64(1) {
		t.Fatalf("open_in_app = %v", opened)
	}
	var open appwindows.OpenEvent
	if ev := alice.next(); ev.Type != appwindows.EventOpen || json.Unmarshal(ev.Data, &open) != nil || open.Path != want {
		t.Fatalf("the person's window got %+v", ev)
	}
	if ran := l.toolOK(raw, "run_app_command", map[string]any{"command": "theme_dark"}); ran["windows"] != float64(1) {
		t.Fatalf("run_app_command = %v", ran)
	}
	var command appwindows.CommandEvent
	if ev := alice.next(); ev.Type != appwindows.EventCommand || json.Unmarshal(ev.Data, &command) != nil || command.ID != "themeDark" {
		t.Fatalf("the person's window got %+v", ev)
	}

	theirs := l.toolOK(l.controlToken(l.bob, "bob's"), "open_in_app", map[string]any{"screen": "boards"})
	if theirs["windows"] != float64(1) {
		t.Fatalf("bob's open_in_app = %v", theirs)
	}
	if ev := bob.next(); ev.Type != appwindows.EventOpen || !strings.Contains(string(ev.Data), fmt.Sprintf("/w/%d/boards", l.one)) {
		t.Fatalf("bob's window got %+v, the first event after ready: nothing of alice's reached it", ev)
	}
	for name, args := range map[string]map[string]any{
		"another person's private document": {"document": map[string]any{"space_id": l.alice.private, "path": "x.md"}},
		"a space of another workspace":      {"board": map[string]any{"space_id": l.alicePrivate2, "board_id": 1}},
		"an admin's screen":                 {"screen": "admin/members"},
	} {
		if _, refused, text := l.tool(l.controlToken(l.bob, name), "open_in_app", args); !refused {
			t.Fatalf("bob opening %s: %s", name, text)
		}
	}

	if got := l.status("", l.windowsPath(l.one)); got != http.StatusUnauthorized {
		t.Fatalf("no session = %d", got)
	}
	if got := l.status(l.bob.cookie, l.windowsPath(l.two)); got != http.StatusNotFound && got != http.StatusForbidden {
		t.Fatalf("someone who is no member of the workspace = %d", got)
	}
	req, err := http.NewRequest(http.MethodGet, l.windowsPath(l.one), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+raw)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("an access token on the stream = %d", res.StatusCode)
	}

	_ = elsewhere.body.Close()
	_ = alice.body.Close()
	_ = bob.body.Close()
}

func TestATokenChangesItsOwnersChatDefaultsAndNeverTheDefaultPermission(t *testing.T) {
	s := newStack(t)
	path := func(workspace int64) string { return fmt.Sprintf("/api/workspaces/%d/chat-preferences", workspace) }
	read := func(cookie string, workspace int64) map[string]any {
		t.Helper()
		code, body := s.browser(cookie, http.MethodGet, path(workspace), nil)
		if code != http.StatusOK {
			t.Fatalf("chat preferences = %d %v", code, body)
		}
		return body
	}
	plain, _ := s.newToken(s.bob.cookie, s.one, "reader")
	raw := s.controlToken(s.bob, "bob's")
	change := map[string]any{"chat_defaults": map[string]any{"effort": "high", "agent_activity": "hidden"}}
	if _, refused, text := s.tool(plain, "update_my_settings", change); !refused || !strings.Contains(text, "token_app_control_off") {
		t.Fatalf("without the switch: refused %v, %s", refused, text)
	}
	allow := map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"effort": "high", "cli_permissions": "allow_all"}}
	if _, refused, text := s.tool(raw, "update_my_settings", allow); !refused || !strings.Contains(text, "no tool sets the default permission") {
		t.Fatalf("the default permission over MCP: refused %v, %s", refused, text)
	}
	if s.scalar(`SELECT count(*) FROM chat_preferences`) != 0 || s.scalar(`SELECT count(*) FROM users WHERE locale != ''`) != 0 {
		t.Fatal("a refused call changed something")
	}

	saved := s.toolOK(raw, "update_my_settings", change)["chat_defaults"].(map[string]any)
	if saved["effort"] != "high" || saved["cli_permissions"] != "ask" {
		t.Fatalf("saved = %v", saved)
	}
	if mine := read(s.bob.cookie, s.one); mine["effort"] != "high" || mine["agent_activity"] != "hidden" {
		t.Fatalf("the screen reads %v", mine)
	}
	shown := s.toolOK(plain, "show_settings", map[string]any{})["chat_defaults"].(map[string]any)
	if shown["effort"] != "high" || shown["effective"].(map[string]any)["cli_permissions"] != "ask" {
		t.Fatalf("a token without the switch reads %v", shown)
	}
	for _, workspace := range []int64{s.one, s.two} {
		if hers := read(s.alice.cookie, workspace); hers["effort"] != nil || hers["agent_activity"] != "collapsed" {
			t.Fatalf("another person's in workspace %d: %v", workspace, hers)
		}
	}
}
