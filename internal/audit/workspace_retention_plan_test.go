package audit

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/retention"
)

func planOf(t *testing.T, query string, args ...any) string {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

func TestTheSweepAndTheCountsReadEachPartThroughAnIndexAndNeverScanTheEventsOrAJSONList(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var windows []retention.WorkspaceWindow
	for ws := int64(1); ws <= 100; ws++ {
		windows = append(windows, retention.WorkspaceWindow{Workspace: ws, Keep: 30 * 24 * time.Hour, ChangedAt: now.Add(-60 * 24 * time.Hour), Version: 1, Finished: 1})
	}
	cutoffs := retention.ResolveWorkspaces(retention.Decision{Keep: 365 * 24 * time.Hour}, windows, now)
	parts := cutoffs.Parts()
	if len(parts) != 101 {
		t.Fatalf("%d parts, want the server's and one per window", len(parts))
	}
	for _, part := range []retention.AuditPart{parts[0], parts[1]} {
		where, args := part.Where()
		for name, query := range map[string]string{
			"delete": deleteExpiredSQL(where),
			"count":  countExpiredSQL(where),
		} {
			full := args
			if name == "delete" {
				full = append(append([]any{}, args...), 5000)
			}
			plan := planOf(t, query, full...)
			want := "audit_events_by_workspace (workspace_id=?"
			if part.Workspace == 0 {
				want = "audit_events_by_time (at<?)"
			}
			if !strings.Contains(plan, want) {
				t.Errorf("%s of part %+v doesn't use %q:\n%s", name, part, want, plan)
			}
			for _, bad := range []string{"json_each", "SCAN e", "SCAN audit_events"} {
				if strings.Contains(plan, bad) {
					t.Errorf("%s of part %+v has %q in its plan:\n%s", name, part, bad, plan)
				}
			}
		}
	}
}
