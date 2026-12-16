package publish

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestRemovalChecksLookUpPathsThroughTheIndexAndNeverScanTheHistory(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	statements := map[string]string{
		"public read": `SELECT EXISTS (SELECT 1 FROM publication_snapshots n JOIN publications p ON p.id = n.publication_id WHERE p.id = ? AND NOT ` + removedSince + `)`,
		"list":        `SELECT ` + columns + ` FROM publications WHERE id = ?`,
		"update":      `UPDATE publication_snapshots SET content = '' WHERE publication_id = ? AND NOT EXISTS (SELECT 1 FROM publications p JOIN publication_snapshots n ON n.publication_id = p.id WHERE n.publication_id = publication_snapshots.publication_id AND ` + removedSince + `)`,
	}
	for name, stmt := range statements {
		rows, err := d.QueryContext(ctx, "EXPLAIN QUERY PLAN "+stmt, 1)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var searched int
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(detail, "document_removals") {
				if !strings.Contains(detail, "SEARCH") || !strings.Contains(detail, "INDEX document_removals_by_path (space_id=? AND space_generation=? AND path=?") {
					t.Errorf("%s: the removal history is read by %q, want a search of document_removals_by_path by path", name, detail)
				}
				searched++
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		if searched == 0 {
			t.Errorf("%s: the plan never reads the removal history", name)
		}
	}
}
