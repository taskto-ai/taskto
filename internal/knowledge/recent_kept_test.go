package knowledge

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestRecentFilesAskForAccessAgainBeforeTheyAnswer(t *testing.T) {
	w := newWorld(t, Options{})
	expect(t, w.alice.do(http.MethodPut, spacePath(w.team, "/docs/plan.md"), map[string]string{"content": "x"}), http.StatusCreated)
	route := fmt.Sprintf("/api/workspaces/%d/recent-files", w.ws)
	w.e.store.beforeRecentCheck = func() {
		w.e.store.beforeRecentCheck = nil
		expect(t, w.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.ws, w.team.ID, w.bob.id), nil), http.StatusNoContent)
	}
	rec := w.bob.do(http.MethodGet, route, nil)
	expect(t, rec, http.StatusOK)
	if files := decode[RecentFileList](t, rec).Files; len(files) != 0 {
		t.Fatalf("a member removed while the list was made got %v", recentPaths(files))
	}
}

func keptPaths(t *testing.T, s *Store, sp access.Space) []keptChange {
	t.Helper()
	changes, _, err := s.fillRecent(ctx, sp)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Clone(changes)
}

func TestKeptRecentFilesFollowEveryChangeWithoutAWalk(t *testing.T) {
	s, dir := newStore(t, Options{LargeFileSize: 100})
	sp := writable(1)
	keptPaths(t, s, sp)
	check := func(step string) {
		t.Helper()
		got, walked, err := s.fillRecent(ctx, sp)
		if err != nil || walked {
			t.Fatalf("%s: walked = %v, %v", step, walked, err)
		}
		if want := keptPaths(t, New(dir, Options{LargeFileSize: 100}), sp); !slices.Equal(got, want) {
			t.Fatalf("%s: kept %v, the history says %v", step, got, want)
		}
	}
	first := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	check("the first file")
	must[Result](t)(s.Put(ctx, sp, "b.md", []byte("two"), "", alice, ""))
	check("a second file")
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("three"), first.Doc.Version, alice, ""))
	check("an edit")
	must[Result](t)(s.Put(ctx, sp, "big.bin", bytesOf(200, 'b'), "", alice, ""))
	check("a file kept outside git")
	moved := must[Result](t)(s.Put(ctx, sp, "d/one.md", []byte("1"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "d/two.md", []byte("2"), "", alice, ""))
	must[Result](t)(s.Move(ctx, sp, "d", "e", "", alice, ""))
	check("a folder moved")
	must[Result](t)(s.Put(ctx, sp, "e/one.md", []byte("1b"), moved.Doc.Version, alice, ""))
	must[Result](t)(s.Move(ctx, sp, "b.md", "c/b.md", "", alice, ""))
	check("a move")
	must[Result](t)(s.Delete(ctx, sp, "a.md", "", alice, ""))
	check("a deletion")
}

func TestKeptRecentFilesAreReadAgainWhenDeletionsUseThemUp(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	keptPaths(t, s, sp)
	const files = recentKept + 5
	for i := range files {
		must[Result](t)(s.Put(ctx, sp, fmt.Sprintf("%02d.md", i), []byte("x"), "", alice, ""))
	}
	if got := keptPaths(t, s, sp); len(got) != recentKept {
		t.Fatalf("kept %d files, want %d", len(got), recentKept)
	}
	for i := files - 1; i >= 5; i-- {
		must[Result](t)(s.Delete(ctx, sp, fmt.Sprintf("%02d.md", i), "", alice, ""))
	}
	if got := keptPaths(t, s, sp); len(got) != 5 {
		t.Fatalf("after the deletions %v, want the five oldest", got)
	}
}

func TestRecentFilesOfAnEarlierSpaceAreNotThoseOfItsReplacement(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	sp.Generation = 1
	keptPaths(t, s, sp)
	must[Result](t)(s.Put(ctx, sp, "old.md", []byte("x"), "", alice, ""))
	next := sp
	next.Generation = 2
	if got, ok := s.state(sp.ID).recentOf(next); ok {
		t.Fatalf("the replacement was given %v", got)
	}
}

func TestWarmRecentReadsEverySpaceOnceAfterARestart(t *testing.T) {
	first, dir := newStore(t, Options{})
	spaces := []access.Space{writable(1), writable(2)}
	for _, sp := range spaces {
		must[Result](t)(first.Put(ctx, sp, "a.md", []byte("x"), "", alice, ""))
	}
	restarted := New(dir, Options{})
	if err := restarted.WarmRecent(ctx, func(context.Context) ([]access.Space, error) { return spaces, nil }); err != nil {
		t.Fatal(err)
	}
	for _, sp := range spaces {
		if got, ok := restarted.state(sp.ID).recentOf(sp); !ok || len(got) != 1 {
			t.Fatalf("space %d after the warm-up: %v, %v", sp.ID, got, ok)
		}
	}
}
