package search

import (
	"math/rand/v2"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func (w *world) markPrivate(sp access.Space, path string, folder bool) {
	w.e.t.Helper()
	w.exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder)
		SELECT id, generation, ?, ? FROM spaces WHERE id = ?`, path, folder, sp.ID)
}

func (w *world) paths(res Results) []string {
	out := []string{}
	for _, r := range res.Results {
		out = append(out, r.Path)
	}
	slices.Sort(out)
	return out
}

func TestAnAgentsSearchLeavesPrivatePathsOut(t *testing.T) {
	w := newWorld(t)
	team := w.generationOf(w.team)
	team.Access = access.Write
	for name, text := range map[string]string{
		"open.md":           "a kumquat in the open",
		"memo.md":           "a kumquat in a private file",
		"pay/salaries.md":   "a kumquat in a private folder",
		"pay/deep/more.md":  "a kumquat deeper in it",
		"payroll.md":        "a kumquat in a file that only starts with the folder's name",
		"other/pay/open.md": "a kumquat in a folder that only ends with the folder's name",
	} {
		w.put(w.owner, team, name, text)
	}
	if _, err := w.e.idx.Sync(ctx, team); err != nil {
		t.Fatal(err)
	}
	w.markPrivate(team, "memo.md", false)
	w.markPrivate(team, "pay", true)

	spaces := []access.Space{team}
	everyone, err := w.e.idx.Search(ctx, w.e.spaces, w.owner.id, w.ws, spaces, Query{Text: "kumquat"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.paths(everyone); len(got) != 6 {
		t.Fatalf("a person's own search finds %v", got)
	}
	for _, q := range []Query{{Text: "kumquat", ExcludeAgentPrivate: true}, {Text: "kumquat", ExcludeAgentPrivate: true, Limit: 2}} {
		res, err := w.e.idx.Search(ctx, w.e.spaces, w.owner.id, w.ws, spaces, q)
		if err != nil {
			t.Fatal(err)
		}
		got := w.paths(res)
		want := []string{"open.md", "other/pay/open.md", "payroll.md"}
		if q.Limit == 2 {
			if len(got) != 2 || res.NextOffset == nil {
				t.Fatalf("a page of 2 = %v, next %v: hidden paths took the page's places", got, res.NextOffset)
			}
			want = got
		}
		if !slices.Equal(got, want) {
			t.Fatalf("an agent's search finds %v, want %v", got, want)
		}
	}
}

func TestAnAgentsSemanticSearchLeavesPrivatePathsOut(t *testing.T) {
	w := newWorld(t)
	account := w.setModel()
	key := Embeddings{Account: account, Model: fakeModel}.key()
	team := w.generationOf(w.team)
	docs := w.fillVectors(team, key, 6, 1, fakeDims, 3)
	if len(docs) != 6 {
		t.Fatalf("fixture: %d documents", len(docs))
	}
	w.exec(`UPDATE search_docs SET path = 'pay/' || id || '.md' WHERE id IN (?, ?)`, docs[0], docs[1])
	w.markPrivate(team, "pay", true)
	qv := randomVector(rand.New(rand.NewPCG(5, 5)), fakeDims)
	found := must[[]near](t)(w.e.idx.nearest(ctx, w.ws, spacesJSON(t, team), rankEndpoint{key: key, baseURL: w.e.embed.srv.URL + "/v1"}, qv, 10))
	if len(found) == 0 {
		t.Fatal("fixture: nothing is found")
	}
	kept := must[[]near](t)(w.e.idx.withoutAgentPrivate(ctx, found))
	if len(kept) != len(found)-2 {
		t.Fatalf("%d of %d passages kept: the two under the private folder must go", len(kept), len(found))
	}
	for _, n := range kept {
		if n.doc == docs[0] || n.doc == docs[1] {
			t.Fatalf("a passage of a private document is kept: %v", n)
		}
	}
}

func TestAnAgentsHybridSearchLeavesPrivatePathsOut(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.put(w.owner, w.team, "harbour.md", "# Harbour\n\nThe maritime quokka log.\n")
	w.put(w.owner, w.team, "pay/harbour.md", "# Harbour\n\nThe maritime quokka payroll.\n")
	team := w.generationOf(w.team)
	team.Access = access.Write
	if _, err := w.e.idx.Sync(ctx, team); err != nil {
		t.Fatal(err)
	}
	w.e.embedAll()
	w.markPrivate(team, "pay", true)

	open := must[Results](t)(w.e.idx.searchIndex(ctx, w.ws, []access.Space{team}, Query{Text: "sea"}))
	if open.Mode != ModeHybrid || len(open.Results) != 2 {
		t.Fatalf("a person's own search: %+v", open)
	}
	res := must[Results](t)(w.e.idx.searchIndex(ctx, w.ws, []access.Space{team}, Query{Text: "sea", ExcludeAgentPrivate: true}))
	if res.Mode != ModeHybrid || !slices.Equal(w.paths(res), []string{"harbour.md"}) {
		t.Fatalf("an agent's search: %+v", res)
	}
}

func TestAnAgentsPendingCountLeavesPrivateDocumentsOut(t *testing.T) {
	w := newWorld(t)
	w.setModel()
	w.put(w.owner, w.team, "harbour.md", "# Harbour\n\nThe maritime quokka log.\n")
	team := w.generationOf(w.team)
	team.Access = access.Write
	if _, err := w.e.idx.Sync(ctx, team); err != nil {
		t.Fatal(err)
	}
	w.e.embedAll()
	w.put(w.owner, w.team, "pay/quay.md", "# Quay\n\nThe maritime quokka payroll.\n")
	w.put(w.owner, w.team, "quay.md", "# Quay\n\nThe maritime quokka quay.\n")
	if _, err := w.e.idx.Sync(ctx, team); err != nil {
		t.Fatal(err)
	}
	w.markPrivate(team, "pay", true)

	pending := func(q Query) int {
		res := must[Results](t)(w.e.idx.searchIndex(ctx, w.ws, []access.Space{team}, q))
		for _, n := range res.Notices {
			if n.Code == NoticePending {
				return n.Count
			}
		}
		return 0
	}
	if got := pending(Query{Text: "sea"}); got != 2 {
		t.Fatalf("a person's own search counts %d pending documents, want 2", got)
	}
	if got := pending(Query{Text: "sea", ExcludeAgentPrivate: true}); got != 1 {
		t.Fatalf("an agent's search counts %d pending documents, want 1: the private one is not its to count", got)
	}
}
