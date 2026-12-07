package dbtest

import (
	"context"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
)

func TestAFailedBuildOfTheTemplateIsTriedAgainByTheNextCall(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	buildMu.Lock()
	image, names = nil, nil
	buildMu.Unlock()

	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if _, err := Migrate(ctx, d); err == nil {
		t.Fatal("a template that cannot be built must fail the call")
	}
	t.Setenv("TMPDIR", t.TempDir())
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatalf("a later call must build the template again: %v", err)
	}
}
