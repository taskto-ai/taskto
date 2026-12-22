package search

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func (e *env) seedDocs(n int, text func(i int) (access.Space, string)) {
	e.t.Helper()
	tx, err := e.idx.db.BeginTx(ctx, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := range n {
		sp, body := text(i)
		path := fmt.Sprintf("seeded/%d.md", i)
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO search_docs (space_id, path, version, markdown, title, text_format)
			VALUES (?, ?, ?, 1, ?, ?) RETURNING id`, sp.ID, path, fmt.Sprintf("v%d", i), "seeded", textFormat).Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO search_fts (rowid, path, title, body) VALUES (?, ?, 'seeded', ?)`,
			id, path, body); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
}

func (f *fakeEmbeddings) sentCount(s string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, in := range f.inputs {
		if strings.Contains(in, s) {
			n++
		}
	}
	return n
}

func TestOneListingOfPendingDocumentsServesManyOfThem(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	const docs = 600
	w.e.seedDocs(docs, func(i int) (access.Space, string) { return w.team, fmt.Sprintf("an automobile, number %d", i) })
	listings := 0
	w.e.idx.afterPending = func() { listings++ }
	before := w.e.embed.calls.Load()
	w.e.embedAll()

	if listings > docs/128+2 {
		t.Fatalf("%d listings of the pending documents for %d documents", listings, docs)
	}
	if n := w.e.spaceChunks(w.team); n != docs {
		t.Fatalf("%d chunks for %d documents", n, docs)
	}
	if calls := w.e.embed.calls.Load() - before; calls != docs {
		t.Fatalf("%d requests for %d one-chunk documents: a request carries one document's text", calls, docs)
	}
}

func TestConsentWithdrawnMidBatchStopsTheRestOfTheBatch(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.consent(w.owner, w.secret)
	w.e.seedDocs(40, func(i int) (access.Space, string) {
		if i%2 == 0 {
			return w.team, fmt.Sprintf("a team automobile %d", i)
		}
		return w.secret, fmt.Sprintf("a withdrawn mangosteen %d", i)
	})
	listings := 0
	w.e.idx.afterPending = func() { listings++ }
	withdrawn := -1
	w.e.idx.afterEmbedRequest = func() {
		w.e.idx.afterEmbedRequest = nil
		withdrawn = w.e.embed.sentCount("mangosteen")
		expect(t, w.owner.do(http.MethodPut, embeddingURL(w.secret), map[string]bool{"enabled": false}), http.StatusOK)
	}
	if n := must[int](t)(w.e.idx.embedPending(ctx)); n != 40 || listings != 1 {
		t.Fatalf("one pass took %d documents in %d listings", n, listings)
	}
	if withdrawn != 0 || w.e.embed.sentCount("mangosteen") != 0 {
		t.Fatalf("sent %d texts of the space before and %d in all", withdrawn, w.e.embed.sentCount("mangosteen"))
	}
	if n := w.e.spaceChunks(w.secret); n != 0 {
		t.Fatalf("%d chunks stored for a space whose consent was withdrawn", n)
	}
	if n := w.e.spaceChunks(w.team); n != 20 {
		t.Fatalf("%d chunks of the consenting space", n)
	}
}
