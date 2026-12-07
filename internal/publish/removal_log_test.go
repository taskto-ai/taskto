package publish

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestARemovalThatCannotBeRecordedReturnsItsErrorInsteadOfFailingOpen(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	var got error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("recording a removal on a closed database panicked: %v", r)
			}
		}()
		got = RemovalLog(d)(access.Space{ID: 1, WorkspaceID: 1}, "a.md")
	}()
	if got == nil {
		t.Fatal("recording a removal on a closed database returned no error, so the delete would go ahead")
	}
}
