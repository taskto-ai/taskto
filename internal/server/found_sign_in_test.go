package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/serverkey"
)

func TestASignInFoundInTheAgentsBrowserIsToldWithWhatItAndItsTokenDid(t *testing.T) {
	var accounts *auth.Service
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		o.AccountsReady = func(a *auth.Service) { accounts = a }
		o.Routines = routines.New(db)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
		key, err := serverkey.Load(o.BackupDataDir)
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
	login := s.request(http.MethodPost, "/api/login", map[string]any{"email": "alice@example.com", "password": fakePassword}, sameOrigin(""))
	cookie := sessionCookie(login)
	if login.Code != http.StatusOK || cookie == "" {
		t.Fatalf("login = %d", login.Code)
	}
	raw, _ := s.newToken(cookie, s.one, "made there")
	s.toolOK(raw, "propose_routine", map[string]any{"notify": "always", "title": "Weekly", "prompt": "check the board",
		"calendar": map[string]any{"at": "08:00", "time_zone": "UTC"}})

	if code, body := s.browser(cookie, http.MethodPost, s.mySkills(s.one, ""), skillBody("quiet-rule")); code != http.StatusCreated {
		t.Fatalf("skill = %d %v", code, body)
	}

	hash := ""
	for _, c := range login.Result().Cookies() {
		if found, ok := browser.LoginOf(c.Name, c.Value); ok {
			hash = found
		}
	}
	for range 2 {
		if _, err := accounts.EndAgentBrowserLogins(t.Context(), s.alice.id, []string{hash}); err != nil {
			t.Fatal(err)
		}
	}

	_, body := s.browser(s.alice.cookie, http.MethodGet, "/api/me/found-sign-ins", nil)
	reports, _ := body["sign_ins"].([]any)
	if len(reports) != 1 {
		t.Fatalf("reports = %v", body)
	}
	did := map[string]map[string]any{}
	for _, g := range reports[0].(map[string]any)["groups"].([]any) {
		for _, a := range g.(map[string]any)["actions"].([]any) {
			did[a.(map[string]any)["action"].(string)] = a.(map[string]any)
		}
	}
	if skill := did["skill_created"]; skill == nil || skill["personal"] != true || skill["name"] != "Title of quiet-rule" || did["routine_created"]["personal"] != false {
		t.Errorf("the skill kept for later chats = %v", skill)
	}
	if did["access_token_created"] == nil || did["routine_created"] == nil || did["routine_created"]["name"] != "Weekly" {
		t.Errorf("actions = %v", did)
	}
	notices := func(cookie string) int {
		t.Helper()
		_, inbox := s.browser(cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
		n := 0
		for _, item := range inbox["notifications"].([]any) {
			if item.(map[string]any)["kind"] == "sign_in_found" {
				n++
			}
		}
		return n
	}
	if n := notices(s.alice.cookie); n != 1 {
		t.Errorf("%d notices, want 1", n)
	}
	if n := notices(s.bob.cookie); n != 0 {
		t.Errorf("another member has %d notices", n)
	}
	if _, others := s.browser(s.bob.cookie, http.MethodGet, "/api/me/found-sign-ins", nil); len(others["sign_ins"].([]any)) != 0 {
		t.Errorf("another member reads %v", others)
	}
}
