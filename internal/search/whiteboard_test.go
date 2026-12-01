package search

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/knowledge"
)

func TestWhiteboardTextIsIndexedAsTheDocumentsText(t *testing.T) {
	w := newWorld(t)
	sp := w.team
	board := `{"version":1,"shapes":[
		{"id":"one","type":"sticky","color":"amber","text":"the orchard rotation"},
		{"id":"two","type":"rect","color":"blue","w":10,"h":10}]}`
	created := must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "plan.whiteboard.json", []byte(board), "", by, ""))
	res := w.find(sp, "orchard")
	wantPaths(t, res, "plan.whiteboard.json")
	r := res.Results[0]
	if r.Title != "plan.whiteboard" || r.Commit != created.Commit || r.Version != created.Doc.Version ||
		r.SpaceID != sp.ID || r.Match != "text" || r.Score <= 0 {
		t.Fatalf("result = %+v", r)
	}
	if text, hits := snippetText(r); hits != "orchard" || !strings.Contains(text, "the orchard rotation") {
		t.Fatalf("snippet = %+v", r.Snippet)
	}
	var body string
	err := w.e.idx.db.QueryRowContext(ctx, `SELECT f.body FROM search_docs d
		JOIN search_fts f ON f.rowid = d.id WHERE d.space_id = ? AND d.path = ?`,
		sp.ID, "plan.whiteboard.json").Scan(&body)
	if err != nil || body != "the orchard rotation" {
		t.Fatalf("the indexed text is %q, %v", body, err)
	}

	edited := `{"version":1,"shapes":[
		{"id":"one","type":"sticky","color":"amber","text":"the vineyard rotation"}]}`
	doc := must[knowledge.Doc](t)(w.e.kb.Read(ctx, sp, "plan.whiteboard.json", ""))
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "plan.whiteboard.json", []byte(edited), doc.Version, by, ""))
	wantPaths(t, w.find(sp, "orchard"))
	res = w.find(sp, "vineyard")
	wantPaths(t, res, "plan.whiteboard.json")
	if text, hits := snippetText(res.Results[0]); hits != "vineyard" || !strings.Contains(text, "the vineyard rotation") {
		t.Fatalf("snippet after the edit = %+v", res.Results[0].Snippet)
	}
}

func TestAWhiteboardWithoutTextIsIndexedByItsNameAlone(t *testing.T) {
	w := newWorld(t)
	sp := w.team
	board := `{"version":1,"shapes":[{"id":"one","type":"rect","color":"blue","w":10,"h":10}]}`
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "quiet.whiteboard.json", []byte(board), "", by, ""))
	res := w.find(sp, "quiet")
	wantPaths(t, res, "quiet.whiteboard.json")
	if text, _ := snippetText(res.Results[0]); strings.Contains(text, "rect") {
		t.Fatalf("a board without text carries text in its snippet: %q", text)
	}
}

func TestWhiteboardTextIsEmbeddedWithTheSpacesConsent(t *testing.T) {
	w := newWorld(t)
	sp := w.team
	w.setModel()
	board := `{"version":1,"shapes":[
		{"id":"one","type":"sticky","color":"amber","text":"the automobile maintenance board"},
		{"id":"two","type":"text","color":"teal","text":"and nothing else"}]}`
	must[knowledge.Result](t)(w.e.kb.Put(ctx, sp, "garage.whiteboard.json", []byte(board), "", by, ""))
	res := w.find(sp, "automobile")
	wantPaths(t, res, "garage.whiteboard.json")
	w.e.embedAll()
	if !w.e.embed.sent("automobile maintenance") {
		t.Fatal("the whiteboard's text was not sent for embedding")
	}
	res = w.find(sp, "car")
	if res.Mode != ModeHybrid || res.Notice != "" {
		t.Fatalf("mode = %q notice %q: %+v", res.Mode, res.Notice, res)
	}
	if len(res.Results) != 1 || res.Results[0].Path != "garage.whiteboard.json" || res.Results[0].Match != "semantic" {
		t.Fatalf("car: %+v", res.Results)
	}
	if got := res.Results[0].Snippet; len(got) == 0 || !strings.Contains(got[0].Text, "automobile maintenance") {
		t.Fatalf("the passage = %+v", got)
	}
}
