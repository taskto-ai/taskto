package server

import (
	"fmt"
	"net/http"
	"testing"
)

func (s *stack) placeSpaceHold(space int64) int64 {
	s.t.Helper()
	body := map[string]any{"kind": "space", "space_id": space, "space_generation": s.scalar(`SELECT generation FROM spaces WHERE id = ?`, space), "password": fakePassword}
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), body)
	if code != http.StatusCreated {
		s.t.Fatalf("place = %d %v", code, held)
	}
	return id(held["id"])
}

func (s *stack) withdrawIn(cookie string, space int64, p published) {
	s.t.Helper()
	if code, body := s.browser(cookie, http.MethodDelete, s.publications(s.one, space, fmt.Sprintf("/%d", p.id)), nil); code != http.StatusNoContent {
		s.t.Fatalf("withdraw = %d %v", code, body)
	}
}

func (s *stack) copies(p published) int64 {
	return s.scalar(`SELECT count(*) FROM publication_snapshots WHERE publication_id = ?`, p.id)
}

func TestAWithdrawInAHeldSpaceEndsThePageAndKeepsItsCopyUntilTheReleaseCountedInTheReceipt(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "plans/roadmap.md", "# Roadmap")
	s.put(s.carol.cookie, s.one, s.secret, "elsewhere.md", "# Elsewhere")
	held := s.mustPublish(s.bob.cookie, s.one, s.team, "plans/roadmap.md")
	free := s.mustPublish(s.carol.cookie, s.one, s.secret, "elsewhere.md")
	hold := s.placeSpaceHold(s.team)

	s.withdrawIn(s.bob.cookie, s.team, held)
	s.withdrawIn(s.carol.cookie, s.secret, free)
	s.gone(held.token)
	s.gone(free.token)
	if s.copies(held) != 1 {
		t.Fatal("a withdraw in a held space removed the copy of what was published")
	}
	if s.copies(free) != 0 {
		t.Fatal("a withdraw in a space with no hold kept its copy")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, s.publications(s.one, s.team, fmt.Sprintf("/%d", held.id)), nil); code != http.StatusNotFound {
		t.Fatalf("the detail of a withdrawn publication = %d", code)
	}

	release := s.holdsPath(s.one, fmt.Sprintf("/%d/release", hold))
	code, reply := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword})
	params, _ := reply["params"].(map[string]any)
	if code != http.StatusConflict || reply["code"] != "legal_hold_release_confirmation_required" || id(params["publication_copies"]) != 1 {
		t.Fatalf("release without a receipt = %d %v", code, reply)
	}
	if s.copies(held) != 1 {
		t.Fatal("a refused release removed the copy")
	}
	code, preview := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, fmt.Sprintf("/%d/release-preview", hold)), map[string]any{})
	receipt, _ := preview["receipt"].(map[string]any)
	counts, _ := receipt["counts"].(map[string]any)
	if code != http.StatusOK || id(counts["publication_copies"]) != 1 {
		t.Fatalf("preview = %d %v", code, preview)
	}
	if code, released := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword, "receipt": receipt, "shown": receipt["counts"]}); code != http.StatusOK {
		t.Fatalf("release = %d %v", code, released)
	}
	if s.copies(held) != 0 {
		t.Fatal("the release left the kept copy")
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'legal_hold_released'`).Scan(&details); err != nil ||
		details != `{"audit_events":0,"deleted_records":0,"history_rows":0,"kind":"space","publication_copies":1}` {
		t.Fatalf("details = %s, %v", details, err)
	}
}

func TestAnAdminsWithdrawInAHeldSpaceKeepsTheCopyUntilTheLastHoldIsReleased(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "plans/roadmap.md", "# Roadmap")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "plans/roadmap.md")
	first := s.placeSpaceHold(s.team)
	second := s.placeSpaceHold(s.team)

	if code, body := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/publications/%d", s.one, p.id), nil); code != http.StatusNoContent {
		t.Fatalf("the admin's withdraw = %d %v", code, body)
	}
	s.gone(p.token)
	if s.copies(p) != 1 {
		t.Fatal("an admin's withdraw in a held space removed the copy")
	}

	if code, reply := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, fmt.Sprintf("/%d/release", first)), map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("releasing one of two holds = %d %v", code, reply)
	}
	if s.copies(p) != 1 {
		t.Fatal("the copy went while another hold still covers the space")
	}
	release := s.holdsPath(s.one, fmt.Sprintf("/%d/release", second))
	code, preview := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, fmt.Sprintf("/%d/release-preview", second)), map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("preview = %d %v", code, preview)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword, "receipt": preview["receipt"], "shown": preview["receipt"].(map[string]any)["counts"]}); code != http.StatusOK {
		t.Fatalf("releasing the last hold = %d %v", code, reply)
	}
	if s.copies(p) != 0 {
		t.Fatal("the last release left the copy")
	}
	s.gone(p.token)
}

func TestAReleaseThatDidNotShowTheCopiesItWouldDeleteIsRefusedAndDeletesNothing(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "plans/roadmap.md", "# Roadmap")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "plans/roadmap.md")
	hold := s.placeSpaceHold(s.team)
	s.withdrawIn(s.bob.cookie, s.team, p)

	code, preview := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, fmt.Sprintf("/%d/release-preview", hold)), map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("preview = %d %v", code, preview)
	}
	receipt := preview["receipt"].(map[string]any)
	release := s.holdsPath(s.one, fmt.Sprintf("/%d/release", hold))
	for _, body := range []map[string]any{
		{"password": fakePassword, "receipt": receipt},
		{"password": fakePassword, "receipt": receipt, "shown": map[string]any{"audit_events": 0, "deleted_records": 0, "history_rows": 0}},
	} {
		s.refused(s.alice.cookie, http.MethodPost, release, body, http.StatusConflict, "legal_hold_release_confirmation_required")
	}
	if s.copies(p) != 1 || s.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 ||
		s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'legal_hold_released'`) != 0 {
		t.Fatal("a release that did not show the copies changed something")
	}
}
