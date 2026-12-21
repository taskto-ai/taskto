package search

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
)

func (w *world) indexed() int {
	w.e.t.Helper()
	var n int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM search_docs`).Scan(&n); err != nil {
		w.e.t.Fatal(err)
	}
	return n
}

func hasNotice(res Results, code string) bool {
	for _, n := range res.Notices {
		if n.Code == code {
			return true
		}
	}
	return false
}

func TestNoLimitIndexesEveryDocument(t *testing.T) {
	w := newWorld(t)
	for i := range 6 {
		w.put(w.owner, w.team, fmt.Sprintf("doc%d.md", i), "# Thimble")
	}
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := w.indexed(); n != 6 {
		t.Fatalf("indexed %d documents, want 6", n)
	}
}

func TestTheCorpusLimitLeavesNewDocumentsOutAndSaysSo(t *testing.T) {
	w := newWorld(t)
	w.e.idx.SetMaxDocuments(3)
	for i := range 6 {
		w.put(w.owner, w.team, fmt.Sprintf("doc%d.md", i), "# Thimble")
	}
	err := w.e.idx.syncAll(t.Context())
	if err != nil {
		t.Fatalf("a full corpus must not fail the catch-up: %v", err)
	}
	if n := w.indexed(); n != 3 {
		t.Fatalf("indexed %d documents, want the limit of 3", n)
	}
	_, syncErr := w.e.idx.Sync(t.Context(), w.team)
	var full *CorpusFullError
	if !errors.As(syncErr, &full) || full.Limit != 3 || full.Skipped != 3 {
		t.Fatalf("sync = %v, want a corpus full error for 3 left out", syncErr)
	}
	rec := w.search(w.owner, nil, "thimble")
	expect(t, rec, http.StatusOK)
	res := decode[Results](t, rec)
	if !hasNotice(res, NoticeCorpus) || hasNotice(res, NoticeBehind) {
		t.Fatalf("notices = %+v, want the corpus notice and no catching-up one", res.Notices)
	}
	if len(res.Results) != 3 {
		t.Fatalf("%d results, want the 3 indexed documents", len(res.Results))
	}
}

func TestTheCorpusLimitHoldsUnderParallelSyncsOfDifferentSpaces(t *testing.T) {
	w := newWorld(t)
	w.e.idx.SetMaxDocuments(5)
	spaces := []string{"a", "b", "c", "d"}
	for _, name := range spaces {
		sp := w.createShared(name)
		for i := range 4 {
			w.put(w.owner, sp, fmt.Sprintf("doc%d.md", i), "# Thimble")
		}
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { _ = w.e.idx.syncAll(t.Context()) })
	}
	wg.Wait()
	if n := w.indexed(); n > 5 {
		t.Fatalf("%d documents indexed under a limit of 5", n)
	}
}

func TestLoweringTheCorpusLimitNeverRemovesIndexedDocuments(t *testing.T) {
	w := newWorld(t)
	for i := range 5 {
		w.put(w.owner, w.team, fmt.Sprintf("doc%d.md", i), "# Thimble")
	}
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.e.idx.SetMaxDocuments(2)
	w.put(w.owner, w.team, "late.md", "# Thimble")
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := w.indexed(); n != 5 {
		t.Fatalf("indexed %d documents, want the 5 that were there: a lowered limit removes nothing and admits nothing", n)
	}
	w.e.idx.SetMaxDocuments(0)
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := w.indexed(); n != 6 {
		t.Fatalf("indexed %d documents after turning the limit off, want the left-out one picked up: 6", n)
	}
}

func TestAnUpdateOfAnIndexedDocumentIsNeverRefusedByTheCorpusLimit(t *testing.T) {
	w := newWorld(t)
	w.put(w.owner, w.team, "doc.md", "# Thimble")
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.e.idx.SetMaxDocuments(1)
	var version string
	if err := w.e.db.QueryRow(`SELECT version FROM search_docs WHERE path = 'doc.md'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	expect(t, w.owner.do(http.MethodPut, fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/doc.md", w.team.WorkspaceID, w.team.ID),
		map[string]string{"content": "# Needle", "base_version": version}), http.StatusOK)
	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	rec := w.search(w.owner, nil, "needle")
	expect(t, rec, http.StatusOK)
	if got := decode[Results](t, rec).Results; len(got) != 1 {
		t.Fatalf("the edited document is not searchable by its new text: %+v", got)
	}
}
