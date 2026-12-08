package access

import (
	"fmt"
	"net/http"
	"testing"
)

func TestAccessRequestsAreNeutralScopedAndResolved(t *testing.T) {
	w := newWorld(t)
	endpoint := fmt.Sprintf("/api/workspaces/%d/space-access-requests", w.ws)
	send := func(id int64) {
		t.Helper()
		expect(t, w.mallory.do(http.MethodPost, endpoint, map[string]int64{"space_id": id}), http.StatusNoContent)
	}
	for _, id := range []int64{w.shared.ID, w.shared.ID, w.archived.ID, w.ownerPrivate.ID, w.otherShared.ID, 999999} {
		send(id)
	}
	expect(t, w.mallory.do(http.MethodGet, endpoint, nil), http.StatusForbidden)
	got := decode[struct{ Requests []accessRequest }](t, w.owner.do(http.MethodGet, endpoint, nil)).Requests
	if len(got) != 1 || got[0].UserID != w.mallory.id || got[0].SpaceID != w.shared.ID {
		t.Fatalf("requests = %+v", got)
	}
	other := fmt.Sprintf("/api/workspaces/%d/space-access-requests", w.other)
	if got := decode[struct{ Requests []accessRequest }](t, w.stranger.do(http.MethodGet, other, nil)).Requests; len(got) != 0 {
		t.Fatalf("other workspace: %+v", got)
	}
	w.e.addMember(w.owner, w.shared, w.mallory, RoleViewer)
	if got := decode[struct{ Requests []accessRequest }](t, w.owner.do(http.MethodGet, endpoint, nil)).Requests; len(got) != 0 {
		t.Fatalf("after grant: %+v", got)
	}
	send(w.shared.ID)
	var count int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM space_access_requests`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("after member request: %d, %v", count, err)
	}
}

func TestAccessRequestsRateLimitAndMembershipCleanup(t *testing.T) {
	w := newWorld(t)
	endpoint := fmt.Sprintf("/api/workspaces/%d/space-access-requests", w.ws)
	for range 10 {
		expect(t, w.mallory.do(http.MethodPost, endpoint, map[string]int64{"space_id": 999999}), http.StatusNoContent)
	}
	expect(t, w.mallory.do(http.MethodPost, endpoint, map[string]int64{"space_id": w.shared.ID}), http.StatusNoContent)
	var count int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM space_access_requests`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("limited: %d, %v", count, err)
	}
	expect(t, w.bob.do(http.MethodPost, endpoint, map[string]int64{"space_id": w.e.createShared(w.owner, w.ws, "Another").ID}), http.StatusNoContent)
	expect(t, w.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", w.ws, w.bob.id), nil), http.StatusNoContent)
	if err := w.e.db.QueryRow(`SELECT count(*) FROM space_access_requests`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("membership cleanup: %d, %v", count, err)
	}
}
