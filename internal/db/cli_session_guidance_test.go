package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestServerWithoutCLISessionPrivacyRefusesGuidanceDatabase(t *testing.T) {
	ctx := t.Context()
	d := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	older := migrationsBefore(t, "_cli_session_guidance.sql")
	if _, err := migrate(ctx, d, older); err == nil || !strings.Contains(err.Error(), "which this binary doesn't know") {
		t.Fatalf("expected refusal by a server without CLI session privacy, got %v", err)
	}
}
