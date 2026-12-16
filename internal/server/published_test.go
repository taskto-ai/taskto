package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPublishedScreenUsesCurrentSpaceAccessAndOmitsTokensAndEditActivity(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	for _, space := range []int64{s.bob.private, s.team} {
		s.put(s.bob.cookie, s.one, space, "plan.md", "copy")
		p := s.mustPublish(s.bob.cookie, s.one, space, "plan.md")
		s.content(p.token)
		s.edit(s.bob.cookie, s.one, space, "plan.md", "new private edit")
	}
	route := fmt.Sprintf("/api/workspaces/%d/published", s.one)
	get := func(cookie string, count int, write, last bool) {
		t.Helper()
		code, list := s.browser(cookie, http.MethodGet, route, nil)
		if code != 200 {
			t.Fatal(code, list)
		}
		rows := list["publications"].([]any)
		if len(rows) != count {
			t.Fatalf("got %d want %d", len(rows), count)
		}
		for _, item := range rows {
			p := item.(map[string]any)
			if (p["can_write"] == true) != write || (p["last_opened_at"] != nil) != last {
				t.Fatalf("unexpected metadata %v", p)
			}
			for _, key := range []string{"url", "token", "token_hash", "source_changed", "snapshot_at", "source_version"} {
				if _, ok := p[key]; ok {
					t.Fatalf("exposed %s", key)
				}
			}
		}
		if strings.Contains(fmt.Sprint(list), "new private edit") {
			t.Fatal("edit leaked")
		}
	}
	get(s.bob.cookie, 2, true, true)
	get(s.carol.cookie, 0, false, false)
	s.exec(`INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'viewer')`, s.team, s.carol.id)
	get(s.carol.cookie, 1, false, false)
	s.exec("DELETE FROM space_members WHERE space_id=? AND user_id=?", s.team, s.carol.id)
	get(s.carol.cookie, 0, false, false)
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/published", s.two), nil); code != 404 {
		t.Fatal(code)
	}
	s.exec("UPDATE publications SET space_generation=space_generation+1 WHERE space_id=?", s.team)
	get(s.bob.cookie, 1, true, true)
}
