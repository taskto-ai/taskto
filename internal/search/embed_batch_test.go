package search

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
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

func (w *world) retryBacklog(n int, text string) (clock *time.Time) {
	w.e.t.Helper()
	now := time.Now()
	w.e.idx.now = func() time.Time { return now }
	w.e.seedDocs(n, func(i int) (access.Space, string) { return w.team, fmt.Sprintf("%s %d", text, i) })
	w.exec(`UPDATE search_docs SET embed_tries = 1, embed_after = ?`, now.Add(-time.Minute).UTC().Format(timeFormat))
	return &now
}

func (w *world) sentBefore(text, fresh string) int {
	w.e.t.Helper()
	w.e.embed.mu.Lock()
	defer w.e.embed.mu.Unlock()
	n := 0
	for _, in := range w.e.embed.inputs {
		if strings.Contains(in, fresh) {
			return n
		}
		if strings.Contains(in, text) {
			n++
		}
	}
	w.e.t.Fatalf("%q was never sent", fresh)
	return 0
}

func TestAFreshDocumentOvertakesAFailingBacklogOfAnotherSpace(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.consent(w.owner, w.secret)
	w.retryBacklog(60, "a failing quince")
	w.e.embed.refuse = "quince"
	w.e.idx.afterEmbedRequest = func() {
		w.e.idx.afterEmbedRequest = nil
		w.e.seedDocs(1, func(int) (access.Space, string) { return w.secret, "a fresh kumquat" })
	}
	w.e.embedAll()
	if n := w.sentBefore("quince", "kumquat"); n != embedBatchFailed {
		t.Fatalf("the fresh document waited for %d failing ones, want %d", n, embedBatchFailed)
	}
	if n := w.e.spaceChunks(w.secret); n != 1 {
		t.Fatalf("%d chunks of the fresh document", n)
	}
	var once, more int
	if err := w.e.db.QueryRow(`SELECT count(*) FILTER (WHERE embed_tries = 2), count(*) FILTER (WHERE embed_tries > 2)
		FROM search_docs WHERE space_id = ?`, w.team.ID).Scan(&once, &more); err != nil {
		t.Fatal(err)
	}
	if once != 60 || more != 0 {
		t.Fatalf("of 60 failing documents %d were tried once more and %d more than once", once, more)
	}
}

func TestAFreshDocumentOvertakesASlowBacklogOfAnotherSpace(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.consent(w.owner, w.secret)
	clock := w.retryBacklog(30, "a slow quince")
	added := false
	w.e.idx.afterEmbedRequest = func() {
		*clock = clock.Add(4 * time.Second)
		if !added {
			added = true
			w.e.seedDocs(1, func(int) (access.Space, string) { return w.secret, "a fresh kumquat" })
		}
	}
	w.e.embedAll()
	if n := w.sentBefore("quince", "kumquat"); n != 3 {
		t.Fatalf("the fresh document waited for %d documents of 4 seconds each, want 3", n)
	}
	if n := w.e.spaceChunks(w.team); n != 30 {
		t.Fatalf("%d of the 30 slow documents were embedded", n)
	}
}

func TestABatchCutShortLeavesTheRestAsItWas(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	clock := w.retryBacklog(30, "a slow quince")
	w.e.idx.afterEmbedRequest = func() { *clock = clock.Add(embedBatchFor) }
	if n := must[int](t)(w.e.idx.embedPending(ctx)); n != 1 {
		t.Fatalf("the batch went on to %d documents", n)
	}
	var untouched int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM search_docs WHERE embed_tries = 1 AND embed_version IS NULL
		AND embed_after < ?`, clock.Add(-embedBatchFor).UTC().Format(timeFormat)).Scan(&untouched); err != nil {
		t.Fatal(err)
	}
	if untouched != 29 {
		t.Fatalf("%d of the 29 documents left are as they were", untouched)
	}
	w.e.embedAll()
	if n := w.e.spaceChunks(w.team); n != 30 {
		t.Fatalf("%d of 30 documents were embedded in the end", n)
	}
}

func TestAnEmbeddingJobStopsWhenItsDocumentIsNoLongerTheOneListed(t *testing.T) {
	long := func(word string) string {
		var b strings.Builder
		for i := range 40 {
			fmt.Fprintf(&b, "# Part %d\n\n%s\n\n", i, strings.Repeat(word+" ", 175))
		}
		return b.String()
	}
	changes := map[string]func(*world, int64, access.Space, int64){
		"the URL moved with its consent": func(w *world, account int64, team access.Space, _ int64) { w.moveEndpoint(account, team.ID) },
		"the model changed with its consent": func(w *world, _ int64, team access.Space, _ int64) {
			w.exec(`UPDATE search_settings SET model = 'another' WHERE workspace_id = ?`, w.ws)
			w.exec(`UPDATE search_embedding_consent SET model = 'another' WHERE space_id = ?`, team.ID)
		},
		"a newer version": func(w *world, _ int64, team access.Space, _ int64) {
			doc := must[knowledge.Doc](w.e.t)(w.e.kb.Read(ctx, team, "long.md", ""))
			must[knowledge.Result](w.e.t)(w.e.kb.Put(ctx, team, "long.md", []byte(long("mangosteen")), doc.Version, by, ""))
			must[string](w.e.t)(w.e.idx.Sync(ctx, team))
		},
		"a consenting replacement with the same numbers": func(w *world, _ int64, team access.Space, id int64) {
			var version string
			if err := w.e.db.QueryRow(`SELECT version FROM search_docs WHERE id = ?`, id).Scan(&version); err != nil {
				w.e.t.Fatal(err)
			}
			fresh := w.replace(team, true)
			w.e.kb.SetSpaceCheck(access.SpaceRowCheck(w.e.db))
			must[knowledge.Result](w.e.t)(w.e.kb.Put(ctx, fresh, "long.md", []byte(long("mangosteen")), "", by, ""))
			must[string](w.e.t)(w.e.idx.Sync(ctx, fresh))
			w.exec(`UPDATE search_docs SET id = ?, version = ? WHERE space_id = ?`, id, version, fresh.ID)
			w.exec(`UPDATE search_fts SET rowid = ? WHERE path = 'long.md'`, id)
		},
	}
	moments := []struct {
		name     string
		hook     func(*Index) *func()
		requests int64
	}{
		{"before its text is read", func(x *Index) *func() { return &x.afterEndpoint }, 0},
		{"between two requests", func(x *Index) *func() { return &x.afterEmbedRequest }, 1},
		{"before its vectors are stored", func(x *Index) *func() { return &x.beforeStore }, 2},
	}
	for name, change := range changes {
		for _, m := range moments {
			t.Run(name+" "+m.name, func(t *testing.T) {
				w := newWorld(t)
				account := w.setModel()
				team := w.generationOf(w.team)
				w.put(w.owner, team, "long.md", long("kumquat"))
				must[string](t)(w.e.idx.Sync(ctx, team))
				id := w.e.docID(team, "long.md")
				hook := m.hook(w.e.idx)
				ran := false
				*hook = func() {
					*hook = nil
					ran = true
					change(w, account, team, id)
				}
				before := w.e.embed.calls.Load()
				must[int](t)(w.e.idx.embedPending(ctx))
				if !ran {
					t.Fatal("fixture: the change never happened")
				}
				if n := w.e.embed.calls.Load() - before; n != m.requests {
					t.Errorf("%d requests, want %d", n, m.requests)
				}
				if w.e.embed.sent("mangosteen") {
					t.Error("text the job did not list was sent")
				}
				if n := w.e.spaceChunks(team); n != 0 {
					t.Errorf("%d chunks were stored for what is there now", n)
				}
			})
		}
	}
}
