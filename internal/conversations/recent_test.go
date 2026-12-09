package conversations

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

var recentAgent int64 = 9000

func (e *env) seed(ws, owner int64, title, created string, archived bool) int64 {
	e.t.Helper()
	recentAgent++
	var archivedAt any
	if archived {
		archivedAt = created
	}
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, created_at, updated_at, archived_at, usage_mark)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0) RETURNING id`, ws, owner, recentAgent, title, created, created, archivedAt).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) recent(ws, user int64, limit int) []int64 {
	e.t.Helper()
	list, err := e.svc.Recent(context.Background(), ws, user, limit)
	if err != nil {
		e.t.Fatal(err)
	}
	return ids(list)
}

func day(n int) string {
	return time.Date(2026, 11, 20+n, 9, 30, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z")
}

func TestRecentIsTheViewersOwnNewestFirstWithoutArchived(t *testing.T) {
	e := newEnv(t, false)
	_, ws := e.setup()
	alice := e.addUser(ws, "alice")
	bob := e.addUser(ws, "bob")
	old := e.seed(ws, alice, "old", day(1), false)
	newest := e.seed(ws, alice, "new", day(3), false)
	e.seed(ws, alice, "archived", day(4), true)
	e.seed(ws, bob, "bobs", day(5), false)
	middle := e.seed(ws, alice, "middle", day(2), false)

	if got, want := e.recent(ws, alice, 20), []int64{newest, middle, old}; !slices.Equal(got, want) {
		t.Fatalf("recent = %v, want %v", got, want)
	}
	if got := e.recent(ws, alice, 2); !slices.Equal(got, []int64{newest, middle}) {
		t.Fatalf("a limit of 2 gave %v", got)
	}
}

func TestRecentRouteReturnsThreeOfTheCallersConversations(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "reader@example.com")
	mine := e.seed(ws, other.id, "the reader's", day(6), false)
	e.seed(e.workspace(owner), owner.id, "other workspace", day(7), false)
	e.seed(ws, owner.id, "archived", day(5), true)
	e.seed(ws, owner.id, "old", day(1), false)
	first := e.seed(ws, owner.id, "first", day(4), false)
	second := e.seed(ws, owner.id, "second", day(3), false)
	third := e.seed(ws, owner.id, "third", day(2), false)
	endpoint := path(ws, "/recent")
	(&client{e: e}).expect(http.StatusUnauthorized, http.MethodGet, endpoint, nil)
	for caller, want := range map[*client][]int64{owner: {first, second, third}, other: {mine}} {
		got := decode[RecentConversations](t, caller.expect(http.StatusOK, http.MethodGet, endpoint, nil))
		if !slices.Equal(ids(got.Conversations), want) {
			t.Fatalf("recent for %d = %v, want %v", caller.id, ids(got.Conversations), want)
		}
	}
}

func TestRecentNeverHoldsAnotherMembersConversationEvenOneSharedWithTheViewer(t *testing.T) {
	e := newEnv(t, false)
	_, ws := e.setup()
	alice := e.addUser(ws, "alice")
	bob := e.addUser(ws, "bob")
	shared := e.seed(ws, bob, "shared with alice", day(2), false)
	if _, err := e.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, shared, alice); err != nil {
		t.Fatal(err)
	}
	mine := e.seed(ws, alice, "mine", day(1), false)

	if got := e.recent(ws, alice, 20); !slices.Equal(got, []int64{mine}) {
		t.Fatalf("alice's recent = %v, want only %d", got, mine)
	}
	if got := e.recent(ws, bob, 20); !slices.Equal(got, []int64{shared}) {
		t.Fatalf("bob's recent = %v, want only %d", got, shared)
	}
	open, archived, byDay, err := e.svc.Counts(context.Background(), ws, alice, time.Time{})
	if err != nil || open != 1 || archived != 0 || len(byDay) != 1 || byDay[day(1)[:10]] != 1 {
		t.Fatalf("alice's counts = %d open, %d archived, %v, %v", open, archived, byDay, err)
	}
}

func TestRecentHoldsNothingOfAnotherWorkspace(t *testing.T) {
	e := newEnv(t, false)
	_, ws := e.setup()
	alice := e.addUser(ws, "alice")
	var other int64
	if err := e.db.QueryRow(`INSERT INTO workspaces (name) VALUES ('Other') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, other, alice); err != nil {
		t.Fatal(err)
	}
	here := e.seed(ws, alice, "here", day(1), false)
	e.seed(other, alice, "there", day(2), false)

	if got := e.recent(ws, alice, 20); !slices.Equal(got, []int64{here}) {
		t.Fatalf("recent = %v, want only %d", got, here)
	}
	open, _, byDay, err := e.svc.Counts(context.Background(), ws, alice, time.Time{})
	if err != nil || open != 1 || len(byDay) != 1 {
		t.Fatalf("counts = %d open, %v, %v", open, byDay, err)
	}
}

func TestADisabledViewerOrOneWhoLeftHasNothing(t *testing.T) {
	for name, remove := range map[string]string{
		"disabled": `UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?1`,
		"left":     `DELETE FROM memberships WHERE user_id = ?1`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			_, ws := e.setup()
			alice := e.addUser(ws, "alice")
			e.seed(ws, alice, "mine", day(1), false)
			e.seed(ws, alice, "archived", day(2), true)
			if got := e.recent(ws, alice, 20); len(got) != 1 {
				t.Fatalf("before: %v", got)
			}
			if _, err := e.db.Exec(remove, alice); err != nil {
				t.Fatal(err)
			}
			if got := e.recent(ws, alice, 20); len(got) != 0 {
				t.Fatalf("recent = %v", got)
			}
			open, archived, byDay, err := e.svc.Counts(context.Background(), ws, alice, time.Time{})
			if err != nil || open != 0 || archived != 0 || len(byDay) != 0 {
				t.Fatalf("counts = %d, %d, %v, %v", open, archived, byDay, err)
			}
		})
	}
}

func TestCountsSplitOpenFromArchivedAndGroupTheWindowByUTCDay(t *testing.T) {
	e := newEnv(t, false)
	_, ws := e.setup()
	alice := e.addUser(ws, "alice")
	e.seed(ws, alice, "a", day(1), false)
	e.seed(ws, alice, "b", day(3), false)
	e.seed(ws, alice, "c", day(3), true)
	e.seed(ws, alice, "d", "2026-11-23T23:59:59.000Z", false)
	e.seed(ws, alice, "e", "2026-11-24T00:00:00.000Z", false)

	since := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	open, archived, byDay, err := e.svc.Counts(context.Background(), ws, alice, since)
	if err != nil {
		t.Fatal(err)
	}
	if open != 4 || archived != 1 {
		t.Fatalf("open %d, archived %d", open, archived)
	}
	want := map[string]int{"2026-11-23": 3, "2026-11-24": 1}
	if fmt.Sprint(byDay) != fmt.Sprint(want) {
		t.Fatalf("by day = %v, want %v", byDay, want)
	}
}

func TestRecentIsBounded(t *testing.T) {
	e := newEnv(t, false)
	_, ws := e.setup()
	alice := e.addUser(ws, "alice")
	for i := range maxRecent + 5 {
		e.seed(ws, alice, fmt.Sprint(i), day(1), false)
	}
	if got := len(e.recent(ws, alice, 100000)); got != maxRecent {
		t.Fatalf("a huge limit gave %d", got)
	}
	for _, limit := range []int{0, -1} {
		if got := e.recent(ws, alice, limit); len(got) != 0 {
			t.Fatalf("limit %d gave %v", limit, got)
		}
	}
}
