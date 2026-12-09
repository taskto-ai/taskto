package search

import (
	"net/http"
	"testing"
)

func TestWikiSearchOmitsPersonalFilesAndIndexesTeamAssets(t *testing.T) {
	w := newWorld(t)
	mine := w.private[w.owner]
	const legacy = "attachments/2026-12-06/report.md"
	const personal = "attachments/.personal/plan.md"
	const asset = "attachments/wiki/asset.md"
	for _, name := range []string{legacy, personal, asset} {
		w.put(w.owner, mine, name, "# Thimble")
	}
	w.put(w.owner, w.team, legacy, "# Thimble")

	if err := w.e.idx.syncAll(t.Context()); err != nil {
		t.Fatal(err)
	}

	rec := w.search(w.owner, nil, "thimble")
	expect(t, rec, http.StatusOK)
	got := decode[Results](t, rec).Results
	if len(got) != 2 {
		t.Fatalf("wiki search: %+v", got)
	}
	for _, r := range got {
		if (r.SpaceID != mine.ID || r.Path != asset) && (r.SpaceID != w.team.ID || r.Path != legacy) {
			t.Fatalf("unexpected wiki hit: %+v", r)
		}
	}
	var count int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM search_docs WHERE space_id = ? AND path IN (?, ?)`, mine.ID, legacy, personal).Scan(&count); err != nil || count != 0 {
		t.Fatalf("personal files reached the index: %d, %v", count, err)
	}
}
