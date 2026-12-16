package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/publish"
	"taskto.ai/taskto/internal/serverkey"
)

func TestPublicationOptionsNeverExpandAnExistingAudienceByDefault(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "secret.md", "secret")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "secret.md")
	route := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	change := func(req map[string]any) {
		if code, body := s.browser(s.bob.cookie, http.MethodPatch, route, req); code != 204 {
			t.Fatal(code, body)
		}
	}
	indexed := func(want bool) {
		t.Helper()
		for _, r := range []string{"/p/" + p.token, "/api/public/p/" + p.token} {
			if got := s.request(http.MethodGet, r, nil).Header().Get("X-Robots-Tag"); (got == "") != want {
				t.Errorf("robots %q want indexed=%v", got, want)
			}
		}
	}
	indexed(false)
	change(map[string]any{"access": "public", "indexable": true})
	indexed(true)
	change(map[string]any{"access": "password", "password": "horse correct"})
	indexed(false)
	member := sameOrigin(s.carol.cookie)
	if rec := s.read(p.token, member); rec.Code != 401 {
		t.Fatal("member bypass without opt-in", rec.Code)
	}
	change(map[string]any{"access": "password", "member_access": true})
	if rec := s.read(p.token, member); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if rec := s.read(p.token); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	if rec := s.read(p.token, member, bearer("ignored")); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	if s.scalar(`SELECT count(*) FROM audit_events WHERE action='publication_access_changed' AND json_extract(details,'$.member_access')=1`) != 1 {
		t.Fatal("missing access audit")
	}
	change(map[string]any{"access": "password", "member_access": false})
	if rec := s.read(p.token, member); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	change(map[string]any{"access": "public"})
	indexed(false)
	s.refused(s.bob.cookie, http.MethodPatch, route, map[string]any{"access": "team", "indexable": true}, 400, "publication_invalid")
	if s.auditCount("publication_access_changed") != 5 {
		t.Fatal("unexpected audits")
	}
}

func TestPublicationAutomaticRefreshRespectsAccessRemovalAndOptOut(t *testing.T) {
	var refresh func(context.Context)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(opts *Options) {
		opts.Auth.Key = key
		opts.Auth.PublicURL = publicOrigin
		opts.PublishReady = func(svc *publish.Service) { refresh = svc.Refresher() }
	})
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	s.put(s.bob.cookie, s.one, s.team, "a.md", "one")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	route := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	automatic := func(on bool) {
		if code, body := s.browser(s.bob.cookie, http.MethodPatch, route, map[string]any{"access": "public", "automatic": on}); code != 204 {
			t.Fatal(code, body)
		}
	}
	check := func(want string) {
		t.Helper()
		refresh(t.Context())
		if got := s.content(p.token); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "two")
	check("one")
	automatic(true)
	check("two")
	check("two")
	if s.auditCount("publication_updated") != 1 {
		t.Fatal("unchanged snapshot refreshed")
	}
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "three")
	s.exec(`UPDATE space_members SET role='viewer' WHERE space_id=? AND user_id=?`, s.team, s.bob.id)
	check("two")
	s.exec(`UPDATE space_members SET role='editor' WHERE space_id=? AND user_id=?`, s.team, s.bob.id)
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	refresh(t.Context())
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	if s.content(p.token) != "two" {
		t.Fatal("changed while paused")
	}
	check("three")
	automatic(false)
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "four")
	check("three")
	automatic(true)
	s.remove(s.bob.cookie, s.one, s.team, "a.md")
	s.put(s.bob.cookie, s.one, s.team, "a.md", "replacement")
	refresh(t.Context())
	s.gone(p.token)
}
