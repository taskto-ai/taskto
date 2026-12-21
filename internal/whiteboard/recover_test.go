package whiteboard

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/knowledge"
)

func TestRecoverReportsAFailureToFindTheUnsavedBoards(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	svc := New(sqlDB, knowledge.New(t.TempDir(), knowledge.Options{}), nil, nil, Options{})
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Recover(ctx); err == nil {
		t.Fatal("Recover reported success when the boards could not be listed")
	}
}
