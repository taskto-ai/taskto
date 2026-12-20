package search

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/knowledge"
)

type indexRows struct{ docs, text, chunks, queued int }

func (e *env) rowsOfDoc(id int64) indexRows {
	e.t.Helper()
	var r indexRows
	err := e.db.QueryRow(`SELECT
		(SELECT count(*) FROM search_docs WHERE id = ?1),
		(SELECT count(*) FROM search_fts WHERE rowid = ?1),
		(SELECT count(*) FROM search_chunks WHERE doc_id = ?1),
		(SELECT count(*) FROM search_docs WHERE id = ?1 AND embed_version IS NULL)`, id).Scan(&r.docs, &r.text, &r.chunks, &r.queued)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) docID(sp access.Space, path string) int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRow(`SELECT id FROM search_docs WHERE space_id = ? AND path = ?`, sp.ID, path).Scan(&id); err != nil {
		e.t.Fatalf("%s is not indexed: %v", path, err)
	}
	return id
}

func textHits(res Results) []string {
	out := []string{}
	for _, r := range res.Results {
		if r.Match != "semantic" {
			out = append(out, r.Path)
		}
	}
	return out
}

func wantTextHits(t *testing.T, res Results, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := textHits(res); !slices.Equal(got, want) {
		t.Fatalf("text hits = %q, want %q", got, want)
	}
}

func (e *env) chunksSaying(sp access.Space, word string) int {
	e.t.Helper()
	var n int
	err := e.db.QueryRow(`SELECT count(*) FROM search_chunks c JOIN search_docs d ON d.id = c.doc_id
		WHERE d.space_id = ? AND c.text LIKE '%' || ? || '%'`, sp.ID, word).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) wantNoRowsOf(id int64) {
	e.t.Helper()
	if got := e.rowsOfDoc(id); got != (indexRows{}) {
		e.t.Fatalf("the index kept %+v of a removed document", got)
	}
}

func TestARemovedOrMovedDocumentLeavesNoRowSnippetOrVector(t *testing.T) {
	for _, cache := range []bool{true, false} {
		t.Run(map[bool]string{true: "cached", false: "off"}[cache], func(t *testing.T) {
			w := newWorld(t)
			if !cache {
				w.e.idx.vectors = nil
			}
			w.setModel()
			sp := w.team
			w.put(w.owner, sp, "fleet.md", "# Fleet\n\nOur automobile maintenance schedule.\n")
			w.put(w.owner, sp, "harbour.md", "# Harbour\n\nThe maritime log.\n")
			must[string](t)(w.e.idx.Sync(ctx, sp))
			w.e.embedAll()

			fleet, harbour := w.e.docID(sp, "fleet.md"), w.e.docID(sp, "harbour.md")
			if w.e.rowsOfDoc(fleet).chunks == 0 || w.e.rowsOfDoc(harbour).chunks == 0 {
				t.Fatal("the documents were not embedded")
			}
			wantMeaning := func(q string, want ...string) {
				t.Helper()
				if got := w.meaning(w.alice, q); !slices.Equal(got, want) {
					t.Fatalf("searching %q found by meaning %q, want %q", q, got, want)
				}
			}
			wantMeaning("vehicle", docPath(sp, "fleet.md"), docPath(sp, "harbour.md"))
			wantTextHits(t, w.find(sp, "automobile"), "fleet.md")

			must[knowledge.Result](t)(w.e.kb.Delete(ctx, sp, "fleet.md", "", by, ""))
			wantTextHits(t, w.find(sp, "automobile"))
			wantTextHits(t, w.find(sp, "fleet"))
			if n := w.e.chunksSaying(sp, "automobile"); n != 0 {
				t.Fatalf("%d chunks of a removed document remain", n)
			}
			w.e.wantNoRowsOf(fleet)
			wantMeaning("vehicle", docPath(sp, "harbour.md"))

			must[knowledge.Result](t)(w.e.kb.Move(ctx, sp, "harbour.md", "archive/harbour.md", "", by, ""))
			wantTextHits(t, w.find(sp, "maritime"), "archive/harbour.md")
			wantTextHits(t, w.find(sp, "harbour"), "archive/harbour.md")
			w.e.wantNoRowsOf(harbour)
			wantMeaning("vehicle")
			if n := w.e.spaceChunks(sp); n != 0 {
				t.Fatalf("the space holds %d chunks of documents at paths that no longer exist", n)
			}
			w.e.embedAll()
			wantMeaning("vehicle", docPath(sp, "archive/harbour.md"))
			var left int
			if err := w.e.db.QueryRow(`SELECT count(*) FROM search_docs WHERE space_id = ? AND path IN ('fleet.md', 'harbour.md')`, sp.ID).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%d rows of the old paths remain: %v", left, err)
			}
		})
	}
}

func TestAnEditedDocumentKeepsNoVectorOfItsOldText(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	sp := w.team
	w.put(w.owner, sp, "fleet.md", "# Fleet\n\nOur automobile maintenance schedule.\n")
	must[string](t)(w.e.idx.Sync(ctx, sp))
	w.e.embedAll()
	id := w.e.docID(sp, "fleet.md")
	if w.e.rowsOfDoc(id).chunks == 0 {
		t.Fatal("the document was not embedded")
	}
	doc := must[knowledge.Doc](t)(w.e.kb.Read(ctx, sp, "fleet.md", ""))
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "fleet.md", []byte("# Fleet\n\nA ship on the ocean.\n"), doc.Version, by, ""))
	must[string](t)(w.e.idx.Sync(ctx, sp))
	if n := w.e.rowsOfDoc(id).chunks; n != 0 {
		t.Fatalf("%d chunks of the old text remain before the new text is embedded", n)
	}
	if got := w.meaning(w.alice, "vehicle"); len(got) != 0 {
		t.Fatalf("a document with no vector still answers by meaning: %q", got)
	}
	wantTextHits(t, w.find(sp, "automobile"))
	w.e.embedAll()
	if n := w.e.chunksSaying(sp, "automobile"); n != 0 {
		t.Fatalf("%d chunks of the old text remain after the new text was embedded", n)
	}
	if n := w.e.chunksSaying(sp, "ocean"); n == 0 {
		t.Fatal("the new text was not embedded")
	}
}

func TestARemovedWhiteboardLeavesNoRowTextOrVector(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	sp := w.team
	board := `{"version":1,"shapes":[{"id":"one","type":"sticky","color":"amber","text":"the automobile maintenance board"}]}`
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "garage.whiteboard.json", []byte(board), "", by, ""))
	wantTextHits(t, w.find(sp, "automobile"), "garage.whiteboard.json")
	w.e.embedAll()
	id := w.e.docID(sp, "garage.whiteboard.json")
	if w.e.rowsOfDoc(id).chunks == 0 {
		t.Fatal("the whiteboard's text was not embedded")
	}

	must[knowledge.Result](t)(w.e.kb.Delete(ctx, sp, "garage.whiteboard.json", "", by, ""))
	wantTextHits(t, w.find(sp, "automobile"))
	wantTextHits(t, w.find(sp, "garage"))
	if n := w.e.chunksSaying(sp, "automobile"); n != 0 {
		t.Fatalf("%d chunks of a removed whiteboard remain", n)
	}
	w.e.wantNoRowsOf(id)
	if got := w.meaning(w.alice, "vehicle"); len(got) != 0 {
		t.Fatalf("a removed whiteboard answers by meaning: %q", got)
	}
}

func TestAWhiteboardsOldTextLeavesTheIndexWhenItsTextIsEdited(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	sp := w.team
	board := `{"version":1,"shapes":[{"id":"one","type":"sticky","color":"amber","text":"the automobile maintenance board"}]}`
	created := must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "garage.whiteboard.json", []byte(board), "", by, ""))
	wantTextHits(t, w.find(sp, "automobile"), "garage.whiteboard.json")
	w.e.embedAll()
	edited := `{"version":1,"shapes":[{"id":"one","type":"sticky","color":"amber","text":"the harbour log"}]}`
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "garage.whiteboard.json", []byte(edited), created.Doc.Version, by, ""))
	wantTextHits(t, w.find(sp, "automobile"))
	wantTextHits(t, w.find(sp, "harbour"), "garage.whiteboard.json")
	if n := w.e.chunksSaying(sp, "automobile"); n != 0 {
		t.Fatalf("%d chunks of the old text remain before the new text is embedded", n)
	}
	w.e.embedAll()
	if n := w.e.chunksSaying(sp, "automobile"); n != 0 {
		t.Fatalf("%d chunks of the old text remain after the new text was embedded", n)
	}
	if n := w.e.chunksSaying(sp, "harbour log"); n == 0 {
		t.Fatal("the edited text was not embedded")
	}
}

func (w *world) deleteExpense(u *user, sp access.Space, a appJSON, description string) {
	w.e.t.Helper()
	id := w.rowID(a, description)
	rec := u.do(http.MethodPost, appsURL(sp, fmt.Sprintf("/%d/actions", a.ID)), apps.ClientAction{
		Name: "delete_expense", SurfaceID: apps.SurfaceID(a.ID), SourceComponentID: "add",
		Context: map[string]any{"id": id},
	})
	expect(w.e.t, rec, http.StatusOK)
}

func (w *world) recordIndexRows(id int64) (rows indexRows) {
	w.e.t.Helper()
	err := w.e.db.QueryRow(`SELECT
		(SELECT count(*) FROM search_records WHERE row_id = ?1),
		(SELECT count(*) FROM search_record_fts WHERE rowid = ?1),
		(SELECT count(*) FROM search_record_queue WHERE row_id = ?1), 0`, id).Scan(&rows.docs, &rows.text, &rows.queued, &rows.chunks)
	if err != nil {
		w.e.t.Fatal(err)
	}
	return rows
}

func TestADeletedRecordsTextLeavesTheIndexAndStaysOutAfterItsPurge(t *testing.T) {
	w := newWorld(t)
	a := w.newApp(w.alice, w.team, "Expenses", true)
	w.addRecord(w.alice, w.team, a, "zanzibar lunch")
	w.addRecord(w.alice, w.team, a, "kept dinner")
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "zanzibar"), "zanzibar lunch")
	id := w.rowID(a, "zanzibar lunch")
	if got := w.recordIndexRows(id); got.docs != 1 || got.text != 1 || got.queued != 0 {
		t.Fatalf("an indexed record has %+v", got)
	}

	w.deleteExpense(w.alice, w.team, a, "zanzibar lunch")
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "zanzibar"))
	if got := w.recordIndexRows(id); got != (indexRows{}) {
		t.Fatalf("a deleted record's text stays in the index: %+v", got)
	}
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "kept"), "kept dinner")

	if _, err := w.e.db.Exec(`UPDATE records SET deleted_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	purged, err := apps.New(w.e.db, w.e.spaces).WithFiles(w.e.dataDir).PurgeDeleted(ctx)
	if err != nil || purged != 1 {
		t.Fatalf("purged %d records: %v", purged, err)
	}
	var left int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM records WHERE id = ?`, id).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the record is still stored: %d, %v", left, err)
	}
	if got := w.recordIndexRows(id); got != (indexRows{}) {
		t.Fatalf("a purged record has index rows: %+v", got)
	}
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "zanzibar"))
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "kept"), "kept dinner")
}

func TestAPurgedRecordThatWasNeverSyncedAfterItsDeleteLeavesNoTextBehind(t *testing.T) {
	w := newWorld(t)
	a := w.newApp(w.alice, w.team, "Expenses", true)
	w.addRecord(w.alice, w.team, a, "zanzibar lunch")
	wantRecords(t, "alice", w.searchRecords(w.alice, nil, "zanzibar"), "zanzibar lunch")
	id := w.rowID(a, "zanzibar lunch")
	w.deleteExpense(w.alice, w.team, a, "zanzibar lunch")
	if got := w.recordIndexRows(id); got.text != 1 || got.queued != 1 {
		t.Fatalf("before the next sync a deleted record has %+v, want its old text and a queue entry", got)
	}
	if _, err := w.e.db.Exec(`UPDATE records SET deleted_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if n, err := apps.New(w.e.db, w.e.spaces).WithFiles(w.e.dataDir).PurgeDeleted(ctx); err != nil || n != 1 {
		t.Fatalf("purged %d records: %v", n, err)
	}
	if got := w.recordIndexRows(id); got != (indexRows{}) {
		t.Fatalf("a purged record has index rows: %+v", got)
	}
}
