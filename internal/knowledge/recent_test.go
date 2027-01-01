package knowledge

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestRecentDocuments(t *testing.T) {
	w := newWorld(t, Options{})
	path := spacePath(w.team, "/recent-documents")
	get := func(u *user) []RecentDocument {
		rec := u.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusOK)
		out := decode[RecentDocumentList](t, rec)
		nonnull.Require(t, out)
		return out.Docs
	}
	if docs := get(w.bob); docs == nil || len(docs) != 0 {
		t.Fatalf("empty = %+v", docs)
	}
	put := func(name, content string) Result {
		rec := w.alice.do(http.MethodPut, spacePath(w.team, "/docs/"+name), map[string]string{"content": content})
		expect(t, rec, http.StatusCreated)
		return decode[Result](t, rec)
	}
	put("old.md", "old")
	first := put("again.md", "same")
	deleteDoc := func(name, version string) {
		rec := w.alice.do(http.MethodDelete, spacePath(w.team, "/docs/"+name), map[string]string{"base_version": version})
		expect(t, rec, http.StatusOK)
	}
	deleteDoc("again.md", first.Doc.Version)
	second := put("again.md", "same")
	old := get(w.bob)
	if len(old) != 2 || old[0].Path != "again.md" || old[0].Version != second.Doc.Version || old[0].Time == "" || old[1].Path != "old.md" {
		t.Fatalf("recent = %+v", old)
	}
	history := decode[History](t, w.bob.do(http.MethodGet, spacePath(w.team, "/history/again.md"), nil))
	if old[0].Time != history.Commits[0].Time || history.Commits[0].Commit != second.Commit {
		t.Fatalf("recent time %q does not describe the replacement: %+v", old[0].Time, history.Commits)
	}
	deleteDoc("again.md", second.Doc.Version)
	if docs := get(w.bob); len(docs) != 1 || docs[0].Path != "old.md" {
		t.Fatalf("after deletion = %+v", docs)
	}
	expect(t, w.mallory.do(http.MethodGet, path, nil), http.StatusNotFound)
	expect(t, w.bob.do(http.MethodGet, spacePath(w.alicePrivate, "/recent-documents"), nil), http.StatusNotFound)
	expect(t, w.stranger.do(http.MethodGet, path, nil), http.StatusNotFound)
	expect(t, w.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.ws, w.team.ID, w.bob.id), nil), http.StatusNoContent)
	expect(t, w.bob.do(http.MethodGet, path, nil), http.StatusNotFound)
}

func recentPaths(files []RecentFile) []string {
	paths := []string{}
	for _, f := range files {
		paths = append(paths, fmt.Sprintf("%s/%s", f.SpaceName, f.Path))
	}
	return paths
}

func TestRecentFilesAreThoseThePersonCanReadNow(t *testing.T) {
	w := newWorld(t, Options{})
	route := fmt.Sprintf("/api/workspaces/%d/recent-files", w.ws)
	list := func(u *user) []string {
		t.Helper()
		rec := u.do(http.MethodGet, route, nil)
		expect(t, rec, http.StatusOK)
		out := decode[RecentFileList](t, rec)
		nonnull.Require(t, out)
		paths := recentPaths(out.Files)
		slices.Sort(paths)
		return paths
	}
	same := func(u *user, want ...string) {
		t.Helper()
		if got := list(u); !slices.Equal(got, want) {
			t.Fatalf("recent files = %v, want %v", got, want)
		}
	}
	same(w.bob)
	same(w.alice)

	put := func(u *user, sp access.Space, name string) {
		t.Helper()
		expect(t, u.do(http.MethodPut, spacePath(sp, "/docs/"+name), map[string]string{"content": "x"}), http.StatusCreated)
	}
	put(w.alice, w.team, "plan.md")
	put(w.alice, w.alicePrivate, "secret.md")
	put(w.alice, w.alicePrivate, "attachments/.personal/mine.md")
	private := w.alicePrivate.Name
	same(w.alice, private+"/secret.md", "Team/plan.md")
	same(w.bob, "Team/plan.md")
	same(w.mallory)
	expect(t, w.stranger.do(http.MethodGet, route, nil), http.StatusNotFound)
	expect(t, (&user{e: w.e}).do(http.MethodGet, route, nil), http.StatusUnauthorized)

	space := fmt.Sprintf("/api/workspaces/%d/spaces/%d", w.ws, w.team.ID)
	archive := func(on bool) {
		t.Helper()
		expect(t, w.owner.do(http.MethodPatch, space, map[string]bool{"archived": on}), http.StatusOK)
	}
	archive(true)
	same(w.bob)
	same(w.alice, private+"/secret.md")
	archive(false)
	same(w.bob, "Team/plan.md")
	expect(t, w.owner.do(http.MethodDelete, fmt.Sprintf("%s/members/%d", space, w.bob.id), nil), http.StatusNoContent)
	same(w.bob)
}
