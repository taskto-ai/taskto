package server

import (
	"net/http"
	"testing"
)

func TestGalleryVotesStayWithMemberWorkspaceAndSignedApp(t *testing.T) {
	feed := newGalleryFeed(t)
	s := galleryStack(t, feed)
	refresh := func(seq int64) {
		t.Helper()
		feed.publish(seq, feed.priv, "crm", "stock")
		if code, body := s.browser(s.alice.cookie, http.MethodPost, galleryPath(s.one)+"/refresh", map[string]any{}); code != 200 {
			t.Fatalf("refresh %d: %v", code, body)
		}
	}
	refresh(1)
	get := func(who string, ws int64, wantFirst string, votes int, voted bool) string {
		t.Helper()
		code, body := s.browser(who, http.MethodGet, galleryPath(ws), nil)
		if code != 200 || galleryApps(body)[0] != wantFirst {
			t.Fatalf("listing %d: %v", code, body)
		}
		for _, v := range body["apps"].([]any) {
			item := v.(map[string]any)
			if item["id"] != "stock" {
				continue
			}
			if item["votes"] != float64(votes) || item["voted"] != voted {
				t.Fatalf("wrong count %v", item)
			}
			rev, _ := item["vote_revision"].(string)
			return rev
		}
		t.Fatal("no stock")
		return ""
	}
	revision := get(s.bob.cookie, s.one, "crm", 0, false)
	if revision == "" {
		t.Fatal("no revision")
	}
	put := func(who string, ws int64, app string, on bool, want int) {
		t.Helper()
		code, body := s.browser(who, http.MethodPut, galleryPath(ws)+"/"+app+"/vote", map[string]any{"voted": on, "revision": revision})
		if code != want {
			t.Fatalf("vote %s: got %d, want %d: %v", app, code, want, body)
		}
	}
	put(s.carol.cookie, s.two, "stock", true, http.StatusNotFound)
	put(s.bob.cookie, s.one, "crm", true, http.StatusNotFound)
	put("", s.one, "stock", true, http.StatusUnauthorized)
	put(s.bob.cookie, s.one, "stock", true, http.StatusNoContent)
	put(s.bob.cookie, s.one, "stock", true, http.StatusNoContent)
	get(s.bob.cookie, s.one, "stock", 1, true)
	get(s.alice.cookie, s.one, "stock", 1, false)
	get(s.alice.cookie, s.two, "crm", 0, false)
	put(s.alice.cookie, s.one, "stock", true, http.StatusNoContent)
	get(s.bob.cookie, s.one, "stock", 2, true)
	put(s.alice.cookie, s.one, "stock", false, http.StatusNoContent)
	put(s.alice.cookie, s.one, "stock", false, http.StatusNoContent)
	get(s.alice.cookie, s.one, "stock", 1, false)
	get(s.bob.cookie, s.one, "stock", 1, true)
	if feed.catalogFetches() != 1 {
		t.Fatal("voting fetched a catalog")
	}
	refresh(2)
	put(s.bob.cookie, s.one, "stock", true, http.StatusNotFound)
	put(s.bob.cookie, s.one, "crm", false, http.StatusNotFound)
	put(s.alice.cookie, s.one, "stock", false, http.StatusNoContent)
	get(s.bob.cookie, s.one, "stock", 1, true)
	put(s.bob.cookie, s.one, "stock", false, http.StatusNoContent)
	revision = get(s.bob.cookie, s.one, "crm", 0, false)
	put(s.bob.cookie, s.one, "stock", true, http.StatusNoContent)
	if _, err := s.db.Exec(`UPDATE gallery_state SET key_id='0000000000000000'`); err != nil {
		t.Fatal(err)
	}
	if rev := get(s.bob.cookie, s.one, "crm", 0, false); rev != "" {
		t.Fatal("trusted unknown signer")
	}
	put(s.bob.cookie, s.one, "stock", true, http.StatusNotFound)
	put(s.bob.cookie, s.one, "stock", false, http.StatusNoContent)
	refresh(3)
	revision = get(s.alice.cookie, s.one, "crm", 0, false)
	put(s.bob.cookie, s.one, "stock", true, http.StatusNoContent)
	if _, err := s.db.Exec(`DELETE FROM memberships WHERE workspace_id=? AND user_id=?`, s.one, s.bob.id); err != nil {
		t.Fatal(err)
	}
	get(s.alice.cookie, s.one, "crm", 0, false)
	put(s.alice.cookie, s.one, "stock", true, http.StatusNoContent)
	if _, err := s.db.Exec(`UPDATE gallery_state SET expires_at='2020-01-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	put(s.alice.cookie, s.one, "stock", true, http.StatusNotFound)
	revision = get(s.alice.cookie, s.one, "stock", 1, true)
	put(s.alice.cookie, s.one, "stock", false, http.StatusNoContent)
	if rev := get(s.alice.cookie, s.one, "crm", 0, false); rev != "" {
		t.Fatal("offered a new vote on an expired catalog")
	}
	if s.scalar(`SELECT count(*) FROM gallery_votes`) != 0 {
		t.Fatal("left expired votes")
	}
}
