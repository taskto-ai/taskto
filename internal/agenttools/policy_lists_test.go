package agenttools

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/search"
)

type listWorld struct {
	*world
	svc  *agentpolicy.Service
	open int64
}

func newListWorld(t *testing.T) *listWorld {
	t.Helper()
	w := newWorld(t)
	l := &listWorld{world: w, svc: w.policy(), open: w.otherShared()}
	for _, space := range []int64{w.shared, l.open, w.alicePrivate} {
		w.seed(space, w.one, "note.md", []byte("zanzibar document"))
		var board int64
		if err := w.db.QueryRow(`SELECT id FROM boards WHERE space_id = ?`, space).Scan(&board); err != nil {
			w.ok(w.aliceConv, "create_board", map[string]any{"space_id": space, "name": "Board"})
			board = w.insert(`SELECT id FROM boards WHERE space_id = ?`, space)
		}
		if _, err := w.tools.o.Boards.CreateCard(context.Background(), boards.Actor{UserID: w.alice}, space, board, boards.NewCard{Title: "Card", Body: "zanzibar card"}); err != nil {
			t.Fatal(err)
		}
		app := w.publishedApp(space, "Notes")
		w.record(app, w.alice, "zanzibar record")
	}
	return l
}

func (l *listWorld) deny(spaces ...int64) {
	l.t.Helper()
	policytest.PutDeniedSpaces(l.t, l.db, l.svc, l.one, l.alice, spaces...)
}

func (l *listWorld) spaceIDs(conv int64) []int64 {
	l.t.Helper()
	var ids []int64
	for _, s := range l.ok(conv, "list_spaces", map[string]any{})["spaces"].([]any) {
		ids = append(ids, id(s.(map[string]any)["id"]))
	}
	return ids
}

func (l *listWorld) found(conv int64, tool string, extra map[string]any) []int64 {
	l.t.Helper()
	args := map[string]any{"query": "zanzibar"}
	for k, v := range extra {
		args[k] = v
	}
	var ids []int64
	for _, r := range l.ok(conv, tool, args)["results"].([]any) {
		ids = append(ids, id(r.(map[string]any)["space_id"]))
	}
	return ids
}

func listArgs(tool string) map[string]any {
	if tool == "list_spaces" {
		return map[string]any{}
	}
	return map[string]any{"query": "zanzibar"}
}

var crossSpaceSearches = []string{"search_docs", "search_cards", "search_records"}

func TestListSpacesLeavesOutADeniedSpaceAndSaysNothingOfIt(t *testing.T) {
	l := newListWorld(t)
	for _, conv := range []int64{l.aliceConv, l.bobConv} {
		if got := l.spaceIDs(conv); !slices.Contains(got, l.shared) || !slices.Contains(got, l.open) {
			t.Fatalf("before the policy: %v", got)
		}
	}
	if got := policytest.AllDenials(t, l.db); got != 0 {
		t.Fatalf("a list under no policy counted %d denials", got)
	}
	l.deny(l.shared)
	got := l.spaceIDs(l.aliceConv)
	if slices.Contains(got, l.shared) || !slices.Contains(got, l.open) || !slices.Contains(got, l.alicePrivate) {
		t.Fatalf("alice's spaces under a denied space = %v", got)
	}
	if got := l.spaceIDs(l.bobConv); slices.Contains(got, l.shared) || !slices.Contains(got, l.open) {
		t.Fatalf("bob's spaces under a denied space = %v", got)
	}
	if got := policytest.Denials(t, l.db, l.alice, agentpolicy.ReasonSpace); got != 1 {
		t.Fatalf("one denied list counted %d space denials", got)
	}
	l.deny()
	if got := l.spaceIDs(l.aliceConv); !slices.Contains(got, l.shared) {
		t.Fatalf("after the policy is lifted: %v", got)
	}
}

func TestCrossSpaceSearchesLeaveOutADeniedSpace(t *testing.T) {
	l := newListWorld(t)
	for _, tool := range crossSpaceSearches {
		got := l.found(l.aliceConv, tool, nil)
		if !slices.Contains(got, l.shared) || !slices.Contains(got, l.open) || !slices.Contains(got, l.alicePrivate) || len(got) != 3 {
			t.Fatalf("%s before the policy = %v", tool, got)
		}
	}
	l.deny(l.shared)
	for _, tool := range crossSpaceSearches {
		before := policytest.Denials(t, l.db, l.alice, agentpolicy.ReasonSpace)
		got := l.found(l.aliceConv, tool, nil)
		slices.Sort(got)
		want := []int64{l.alicePrivate, l.open}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s under a denied space = %v, want %v", tool, got, want)
		}
		if after := policytest.Denials(t, l.db, l.alice, agentpolicy.ReasonSpace); after != before+1 {
			t.Fatalf("%s counted %d space denials in one call", tool, after-before)
		}
	}
}

func TestCrossSpaceSearchesDoNotPageToOrCountADeniedSpace(t *testing.T) {
	l := newListWorld(t)
	l.deny(l.shared, l.open)
	for _, tool := range crossSpaceSearches {
		out := l.ok(l.aliceConv, tool, map[string]any{"query": "zanzibar", "limit": 1})
		results := out["results"].([]any)
		if len(results) != 1 || id(results[0].(map[string]any)["space_id"]) != l.alicePrivate {
			t.Fatalf("%s = %v", tool, results)
		}
		if next, ok := out["next_offset"]; ok {
			t.Fatalf("%s offers a next page %v that only a denied space could fill", tool, next)
		}
		if out["incomplete"] == true {
			t.Fatalf("%s reports pending work for a denied space", tool)
		}
	}
}

func TestADeniedSpaceStillAnswersAPersonsOwnSearch(t *testing.T) {
	l := newListWorld(t)
	l.deny(l.shared)
	ctx := context.Background()
	spaces, err := l.tools.o.Access.Readable(ctx, l.alice, l.one)
	if err != nil {
		t.Fatal(err)
	}
	var shared []access.Space
	for _, sp := range spaces {
		if sp.ID == l.shared {
			shared = append(shared, sp)
		}
	}
	if len(shared) != 1 {
		t.Fatalf("a person's own readable spaces lost the denied one: %v", spaces)
	}
	res, err := l.tools.o.Search.Search(ctx, l.tools.o.Access, l.alice, l.one, spaces, search.Query{Text: "zanzibar", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var seen []int64
	for _, r := range res.Results {
		seen = append(seen, r.SpaceID)
	}
	if !slices.Contains(seen, l.shared) {
		t.Fatalf("a person's own search lost the denied space: %v", seen)
	}
}

func TestADeniedSpaceANonMemberCannotReadStaysUnseenEitherWay(t *testing.T) {
	l := newListWorld(t)
	hidden := l.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Hidden') RETURNING id`, l.one)
	l.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, hidden, l.alice)
	l.seed(hidden, l.one, "hidden.md", []byte("zanzibar hidden"))
	for _, denied := range [][]int64{nil, {hidden}} {
		l.deny(denied...)
		if got := l.spaceIDs(l.bobConv); slices.Contains(got, hidden) {
			t.Fatalf("bob lists a space he is not in, denied %v: %v", denied, got)
		}
		if got := l.found(l.bobConv, "search_docs", nil); slices.Contains(got, hidden) {
			t.Fatalf("bob finds a space he is not in, denied %v: %v", denied, got)
		}
	}
	l.deny()
	if got := l.found(l.aliceConv, "search_docs", nil); !slices.Contains(got, hidden) {
		t.Fatalf("alice does not find a space she is in: %v", got)
	}
}

func TestTheListsAreLeftOutThroughEveryTokenOfTheSameCall(t *testing.T) {
	l := newListWorld(t)
	l.deny(l.shared)
	token := "Bearer " + l.capability(l.aliceConv)
	code, out := l.callWith(token, "list_spaces", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("list_spaces = %d %v", code, out)
	}
	for _, s := range out["spaces"].([]any) {
		if id(s.(map[string]any)["id"]) == l.shared {
			t.Fatalf("a capability token lists a denied space: %v", out)
		}
	}
	for _, tool := range crossSpaceSearches {
		code, out := l.callWith(token, tool, map[string]any{"query": "zanzibar"})
		if code != http.StatusOK {
			t.Fatalf("%s = %d %v", tool, code, out)
		}
		for _, r := range out["results"].([]any) {
			if id(r.(map[string]any)["space_id"]) == l.shared {
				t.Fatalf("%s through a capability token finds a denied space: %v", tool, out)
			}
		}
	}
	child := l.childToken()
	for _, tool := range append([]string{"list_spaces"}, crossSpaceSearches...) {
		if code, out := l.callWith(child, tool, listArgs(tool)); code == http.StatusOK {
			t.Fatalf("a child is served %s across spaces: %v", tool, out)
		}
	}
}

type unreadableSpaces struct{ policytest.Allowing }

func (unreadableSpaces) DeniedSpaces(context.Context, int64) ([]int64, error) {
	return nil, context.DeadlineExceeded
}

func TestAPolicyThatCannotBeReadListsNothingAndRefuses(t *testing.T) {
	l := newListWorld(t)
	for _, gate := range []agentpolicy.Gate{unreadableSpaces{}, policytest.Failing{}, nil} {
		l.tools.o.Policy = gate
		for _, tool := range append([]string{"list_spaces"}, crossSpaceSearches...) {
			code, out := l.call(l.aliceConv, tool, listArgs(tool))
			if code != http.StatusInternalServerError {
				t.Fatalf("%s under an unreadable policy %T = %d %v", tool, gate, code, out)
			}
			if _, listed := out["spaces"]; listed {
				t.Fatalf("%s listed spaces under an unreadable policy: %v", tool, out)
			}
			if _, listed := out["results"]; listed {
				t.Fatalf("%s returned results under an unreadable policy: %v", tool, out)
			}
		}
	}
}

func TestTheDeniedSpacesOfAListAreReadAtEachCall(t *testing.T) {
	l := newListWorld(t)
	if got := l.found(l.aliceConv, "search_docs", nil); !slices.Contains(got, l.shared) {
		t.Fatalf("before: %v", got)
	}
	l.deny(l.shared)
	if got := l.found(l.aliceConv, "search_docs", nil); slices.Contains(got, l.shared) {
		t.Fatalf("after: %v", got)
	}
	l.deny()
	if got := l.found(l.aliceConv, "search_docs", nil); !slices.Contains(got, l.shared) {
		t.Fatalf("lifted: %v", got)
	}
}
