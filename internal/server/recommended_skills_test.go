package server

import (
	"net/http"
	"testing"
)

func TestRecommendedSkillsOnlyOptInForCaller(t *testing.T) {
	s := newStack(t)
	path := s.mySkills(s.one, "/recommended")
	code, pack := s.browser(s.bob.cookie, http.MethodGet, path+"?locale=pt-BR", nil)
	if code != http.StatusOK {
		t.Fatalf("list pack: %d %v", code, pack)
	}
	entry := pack["skills"].([]any)[0].(map[string]any)
	if entry["title"] != "Ata de reunião" || entry["body"] == "" {
		t.Fatalf("preview: %v", entry)
	}
	if got := s.scalar("SELECT count(*) FROM skills"); got != 0 {
		t.Fatal("preview installed a skill")
	}
	name := entry["name"].(string)
	req := map[string]any{"name": name, "locale": "pt-BR"}
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]any{"name": name, "locale": "pt-BR", "scope": "workspace"}, 400, "invalid_json")
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]any{"name": name, "locale": "pt-BR", "body": "replacement"}, 400, "invalid_json")
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]any{"name": "unknown", "locale": "en"}, 404, "skill_not_found")
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		token, _ := s.newToken(s.alice.cookie, s.one, "agent")
		var body any
		if method == http.MethodPost {
			body = req
		}
		s.refused(s.bob.cookie, method, s.mySkills(s.two, "/recommended"), body, 404, "workspace_not_found")
		if code, reply := s.api(token, method, path, body); code != 403 || reply["code"] != "token_refused" {
			t.Fatalf("%s with token: %d %v", method, code, reply)
		}
	}
	code, created := s.browser(s.bob.cookie, http.MethodPost, path, req)
	if code != 201 || created["scope"] != "user" || created["origin"] != "recommended:pt-BR:"+name || created["body"] != entry["body"] || created["enabled"] != true {
		t.Fatalf("install: %d %v", code, created)
	}
	if got := s.skillNames(s.bob.cookie, s.mySkills(s.one, "")); !sameNames(got, name) {
		t.Fatalf("own list: %v", got)
	}
	if got := s.skillNames(s.alice.cookie, s.mySkills(s.one, "")); len(got) != 0 {
		t.Fatalf("admin saw recommendation: %v", got)
	}
	s.makeSkill(s.alice.cookie, s.mySkills(s.one, ""), name)
	s.refused(s.alice.cookie, http.MethodPost, path, req, 409, "skill_name_taken")
	if n := s.scalar("SELECT count(*) FROM skills WHERE user_id=? AND body=? AND origin=''", s.alice.id, skillBody(name)["body"]); n != 1 {
		t.Fatal("existing skill overwritten")
	}
	s.afterAdmission(func() { s.removeFromWorkspace(s.carol.id) })
	s.refused(s.carol.cookie, http.MethodPost, path, req, 404, "workspace_not_found")
}
