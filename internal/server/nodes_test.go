package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

func nodesOn(t *testing.T) func(*Options, *sql.DB) {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return func(o *Options, d *sql.DB) {
		o.Auth.Key = key
		o.Nodes = nodes.New(d, key)
	}
}

func TestNodeRoutesAreAbsentWithoutTheService(t *testing.T) {
	s := newStack(t)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/me/nodes/pairing"}, {"GET", "/api/me/nodes"}, {"POST", "/api/me/nodes/1/confirm"},
		{"PUT", "/api/me/nodes/1/workspaces"}, {"DELETE", "/api/me/nodes/1"}, {"POST", "/node/pair"}, {"POST", "/node/pair/account"},
	} {
		rec := s.request(c.method, c.path, map[string]any{"code": "x"}, sameOrigin(s.alice.cookie))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed || strings.Contains(rec.Body.String(), "code") {
			t.Errorf("%s %s = %d, want it not served", c.method, c.path, rec.Code)
		}
	}
	if s.scalar(`SELECT count(*) FROM node_pairings`) != 0 {
		t.Fatal("a code was made")
	}
}

func TestNodeRoutesWorkThroughTheRealServer(t *testing.T) {
	s := newStackDB(t, nodesOn(t), auth.AcceptTokens)
	node := func(cookie string) (int64, string) {
		t.Helper()
		code, made := s.browser(cookie, http.MethodPost, "/api/me/nodes/pairing", map[string]any{"password": fakePassword})
		if code != http.StatusCreated {
			t.Fatalf("pairing = %d %v", code, made)
		}
		rec := s.request(http.MethodPost, "/node/pair", map[string]any{"code": made["code"], "name": "laptop"}, func(r *http.Request) { r.RemoteAddr = "192.0.2.9:1" })
		if rec.Code != http.StatusCreated {
			t.Fatalf("pair = %d %s", rec.Code, rec.Body)
		}
		return id(decode(rec)["node_id"]), decode(rec)["credential"].(string)
	}
	id1, credential := node(s.alice.cookie)
	path := fmt.Sprintf("/api/me/nodes/%d", id1)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/me/nodes/pairing", map[string]any{"password": fakePassword}},
		{"GET", "/api/me/nodes", nil},
		{"POST", path + "/confirm", map[string]any{"password": fakePassword, "workspaces": []int64{}}},
		{"PATCH", path, map[string]any{"name": "desk"}},
		{"PUT", path + "/workspaces", map[string]any{"workspaces": []int64{}}},
		{"DELETE", path, nil},
	} {
		name := c.method + " " + c.path
		if rec := s.request(c.method, c.path, c.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d", name, rec.Code)
		}
		if code, _ := s.api(token, c.method, c.path, c.body); code != http.StatusForbidden {
			t.Errorf("%s with an access token = %d", name, code)
		}
		if c.method != "GET" {
			if rec := s.request(c.method, c.path, c.body, sameOrigin(s.alice.cookie), func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != http.StatusForbidden {
				t.Errorf("%s cross-site = %d", name, rec.Code)
			}
		}
		if c.method != "GET" && !strings.HasSuffix(c.path, "/pairing") {
			if code, _ := s.browser(s.bob.cookie, c.method, c.path, c.body); code != http.StatusNotFound {
				t.Errorf("%s as another person = %d", name, code)
			}
		}
	}
	if code, list := s.browser(s.bob.cookie, http.MethodGet, "/api/me/nodes", nil); code != http.StatusOK || len(list["nodes"].([]any)) != 0 {
		t.Fatalf("another person's list = %d %v", code, list)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path+"/confirm", map[string]any{"password": fakePassword, "workspaces": []int64{s.one}}); code != http.StatusNoContent {
		t.Fatalf("confirm = %d %v", code, body)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPut, path+"/workspaces", map[string]any{"workspaces": []int64{s.one}}); code != http.StatusNotFound {
		t.Fatalf("another person's PUT = %d", code)
	}
	if got := s.scalar(`SELECT count(*) FROM node_workspaces WHERE node_id = ?`, id1); got != 1 {
		t.Fatalf("grants = %d", got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, path, nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if s.scalar(`SELECT count(*) FROM nodes WHERE credential_hash = ?`, []byte(credential)) != 0 {
		t.Fatal("the credential is stored in clear")
	}
	id2, _ := node(s.alice.cookie)
	rec := s.request(http.MethodDelete, fmt.Sprintf("/api/me/nodes/%d", id2), nil, sameOrigin(s.bob.cookie))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("another person's delete = %d", rec.Code)
	}
}

func TestACodeIsRedeemedForItsOwnerWhoeverSendsIt(t *testing.T) {
	s := newStackDB(t, nodesOn(t))
	_, made := s.browser(s.alice.cookie, http.MethodPost, "/api/me/nodes/pairing", map[string]any{"password": fakePassword})
	rec := s.request(http.MethodPost, "/node/pair", map[string]any{"code": made["code"], "name": "laptop"}, sameOrigin(s.bob.cookie), func(r *http.Request) {
		r.Header.Del("Sec-Fetch-Site")
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body)
	}
	if got := s.scalar(`SELECT user_id FROM nodes WHERE id = ?`, id(decode(rec)["node_id"])); got != s.alice.id {
		t.Fatalf("the node belongs to user %d, not the code's owner", got)
	}
}

func TestTheServerRefusesANodesServiceOfAnotherDatabase(t *testing.T) {
	other := openDB(t)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New("test", openDB(t), Options{WebUI: webApp, Nodes: nodes.New(other, key)}); err == nil {
		t.Fatal("a nodes service of another database was mounted")
	}
}

func pairedNode(t *testing.T, s *stack, cookie string, workspaces ...int64) (int64, string) {
	t.Helper()
	code, made := s.browser(cookie, http.MethodPost, "/api/me/nodes/pairing", map[string]any{"password": fakePassword})
	if code != http.StatusCreated {
		t.Fatalf("pairing = %d %v", code, made)
	}
	rec := s.request(http.MethodPost, "/node/pair", map[string]any{"code": made["code"], "name": "laptop"}, func(r *http.Request) { r.RemoteAddr = "192.0.2.9:1" })
	if rec.Code != http.StatusCreated {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body)
	}
	node, credential := id(decode(rec)["node_id"]), decode(rec)["credential"].(string)
	if len(workspaces) > 0 {
		path := fmt.Sprintf("/api/me/nodes/%d/confirm", node)
		if code, body := s.browser(cookie, http.MethodPost, path, map[string]any{"password": fakePassword, "workspaces": workspaces}); code != http.StatusNoContent {
			t.Fatalf("confirm = %d %v", code, body)
		}
	}
	return node, credential
}

func TestComputersIsOnEveryMeReplyExactlyWhenTheRoutesAreServed(t *testing.T) {
	for _, served := range []bool{true, false} {
		var s *stack
		if served {
			s = newStackDB(t, nodesOn(t))
		} else {
			s = newStack(t)
		}
		login := s.request(http.MethodPost, "/api/login", map[string]any{"email": "alice@example.com", "password": fakePassword}, sameOrigin(""))
		if got := decode(login)["computers"]; got != served {
			t.Errorf("served %v: login says %v", served, got)
		}
		if code, me := s.browser(s.alice.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK || me["computers"] != served {
			t.Errorf("served %v: /api/me = %d %v", served, code, me["computers"])
		}
		code, _ := s.browser(s.alice.cookie, http.MethodGet, "/api/me/nodes", nil)
		if (code == http.StatusOK) != served {
			t.Errorf("served %v: the list route answers %d", served, code)
		}
	}
}

func TestCreatingAndConfirmingNeedThePasswordThroughTheRealServer(t *testing.T) {
	s := newStackDB(t, nodesOn(t))
	for _, body := range []map[string]any{nil, {}, {"password": ""}, {"password": "wrong password"}} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, "/api/me/nodes/pairing", body); code != http.StatusBadRequest && code != http.StatusForbidden {
			t.Fatalf("pairing with %v = %d", body, code)
		}
	}
	if s.scalar(`SELECT count(*) FROM node_pairings`) != 0 || s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'node_pairing_created'`) != 0 {
		t.Fatal("a refused request left a code or an audit row")
	}
	node, _ := pairedNode(t, s, s.alice.cookie)
	path := fmt.Sprintf("/api/me/nodes/%d/confirm", node)
	for _, body := range []map[string]any{{"workspaces": []int64{s.one}}, {"password": "wrong password", "workspaces": []int64{s.one}}} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, path, body); code != http.StatusBadRequest && code != http.StatusForbidden {
			t.Fatalf("confirm with %v = %d", body, code)
		}
	}
	if s.scalar(`SELECT count(*) FROM nodes WHERE id = ? AND confirmed_at IS NOT NULL`, node) != 0 || s.scalar(`SELECT count(*) FROM node_workspaces`) != 0 || s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'node_paired'`) != 0 {
		t.Fatal("a refused confirmation changed something")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, map[string]any{"password": fakePassword, "workspaces": []int64{}}); code != http.StatusNotFound {
		t.Fatalf("another person's confirmation with their own password = %d", code)
	}
}

func TestABearerHeaderIsRefusedBeforeTokenAuthenticationEvenWithACookie(t *testing.T) {
	s := newStackDB(t, nodesOn(t), auth.AcceptTokens)
	node, _ := pairedNode(t, s, s.alice.cookie, s.one)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/me/nodes/pairing", map[string]any{"password": fakePassword}},
		{"POST", fmt.Sprintf("/api/me/nodes/%d/confirm", node), map[string]any{"password": fakePassword, "workspaces": []int64{}}},
		{"PATCH", fmt.Sprintf("/api/me/nodes/%d", node), map[string]any{"name": "x"}},
		{"GET", "/api/me/nodes", nil},
	} {
		rec := s.request(c.method, c.path, c.body, sameOrigin(s.alice.cookie), bearer(token))
		if rec.Code != http.StatusForbidden || decode(rec)["code"] != "token_refused" {
			t.Errorf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if s.scalar(`SELECT count(*) FROM audit_events`) != before || s.scalar(`SELECT count(*) FROM access_tokens WHERE last_used_at IS NOT NULL`) != 0 {
		t.Fatal("a refused bearer request was authenticated or audited")
	}
}

func TestRenamingAComputerThroughTheRealServer(t *testing.T) {
	s := newStackDB(t, nodesOn(t))
	node, _ := pairedNode(t, s, s.alice.cookie, s.one)
	path := fmt.Sprintf("/api/me/nodes/%d", node)
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"name": "  desk  "}); code != http.StatusNoContent {
		t.Fatalf("rename = %d %v", code, body)
	}
	if code, list := s.browser(s.alice.cookie, http.MethodGet, "/api/me/nodes", nil); code != http.StatusOK || list["nodes"].([]any)[0].(map[string]any)["name"] != "desk" {
		t.Fatalf("list = %d %v", code, list)
	}
	if s.scalar(`SELECT count(*) FROM audit_events`) != before {
		t.Fatal("a rename was audited")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{"name": "mine"}); code != http.StatusNotFound {
		t.Fatalf("another person's rename = %d", code)
	}
}

func TestSigningOutEverywhereAndChangingThePasswordLeaveComputersPaired(t *testing.T) {
	s := newStackDB(t, nodesOn(t))
	node, _ := pairedNode(t, s, s.alice.cookie, s.one)
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, "/api/me/sessions", nil); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("sign out everywhere = %d %v", code, body)
	}
	change := s.request(http.MethodPost, "/api/me/password", map[string]any{"current_password": fakePassword, "new_password": "another fake test password"}, sameOrigin(s.alice.cookie))
	if change.Code != http.StatusOK && change.Code != http.StatusNoContent {
		t.Fatalf("change password = %d %s", change.Code, change.Body)
	}
	if s.scalar(`SELECT count(*) FROM nodes WHERE id = ? AND confirmed_at IS NOT NULL AND removed_at IS NULL`, node) != 1 || s.scalar(`SELECT count(*) FROM node_workspaces WHERE node_id = ?`, node) != 1 {
		t.Fatal("a paired computer ended with the sessions")
	}
}
