package knowledge

import (
	"fmt"
	"net/http"
	"testing"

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
