package audit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
)

func TestPlanExportNeedsAWorkspace(t *testing.T) {
	d := open(t)
	for _, bad := range []int64{0, -1} {
		if _, err := audit.PlanExport(context.Background(), d, bad, audit.Query{}, 0); !errors.Is(err, audit.ErrNoWorkspace) {
			t.Fatalf("workspace %d: %v", bad, err)
		}
		if err := audit.StreamExport(context.Background(), d, audit.ExportPlan{Workspace: bad}, nil); !errors.Is(err, audit.ErrNoWorkspace) {
			t.Fatalf("stream, workspace %d: %v", bad, err)
		}
	}
}

func TestAnExportHoldsOnlyItsWorkspacesEventsOldestFirst(t *testing.T) {
	d := open(t)
	one := exec(t, d, `INSERT INTO workspaces (name) VALUES ('One')`)
	two := exec(t, d, `INSERT INTO workspaces (name) VALUES ('Two')`)
	first := event(t, d, one, 0, "2026-01-01T00:00:00.000Z", audit.SpaceCreated)
	event(t, d, two, 0, "2026-01-01T00:00:01.000Z", audit.SpaceCreated)
	event(t, d, 0, 0, "2026-01-01T00:00:02.000Z", audit.LoginSucceeded)
	last := event(t, d, one, 0, "2026-01-01T00:00:03.000Z", audit.SpaceUpdated)

	plan, err := audit.PlanExport(context.Background(), d, one, audit.Query{}, 0)
	if err != nil || plan.Events != 2 || plan.LastID != last || plan.More || plan.FirstAt != "2026-01-01T00:00:00.000Z" || plan.LastAt != "2026-01-01T00:00:03.000Z" {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	var got []int64
	err = audit.StreamExport(context.Background(), d, plan, func(e audit.Entry) error {
		got = append(got, e.ID)
		if e.WorkspaceID == nil || *e.WorkspaceID != one {
			t.Fatalf("an event of another workspace: %+v", e)
		}
		return nil
	})
	if err != nil || len(got) != 2 || got[0] != first || got[1] != last {
		t.Fatalf("streamed %v, %v", got, err)
	}
}

func TestAnExportResumesAfterAnEventAndKeepsItsFilters(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('One')`)
	a := event(t, d, ws, 0, "2026-01-01T00:00:00.000Z", audit.SpaceCreated)
	event(t, d, ws, 0, "2026-01-02T00:00:00.000Z", audit.SpaceUpdated)
	c := event(t, d, ws, 0, "2026-01-03T00:00:00.000Z", audit.SpaceCreated)

	plan, err := audit.PlanExport(context.Background(), d, ws, audit.Query{Action: audit.SpaceCreated}, a)
	if err != nil || plan.Events != 1 || plan.LastID != c {
		t.Fatalf("filtered and resumed: %+v, %v", plan, err)
	}
	plan, err = audit.PlanExport(context.Background(), d, ws, audit.Query{From: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)}, 0)
	if err != nil || plan.Events != 1 {
		t.Fatalf("time range: %+v, %v", plan, err)
	}
}

func TestAnExportStopsAtItsPlanWhenEventsArriveWhileItStreams(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('One')`)
	for i := range 3 {
		event(t, d, ws, 0, "2026-01-01T00:00:0"+string(rune('0'+i))+".000Z", audit.SpaceCreated)
	}
	plan, err := audit.PlanExport(context.Background(), d, ws, audit.Query{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	later := event(t, d, ws, 0, "2026-01-01T00:01:00.000Z", audit.SpaceUpdated)
	var got []int64
	if err := audit.StreamExport(context.Background(), d, plan, func(e audit.Entry) error { got = append(got, e.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if int64(len(got)) != plan.Events || got[len(got)-1] == later {
		t.Fatalf("streamed %v past a plan of %d", got, plan.Events)
	}
	next, err := audit.PlanExport(context.Background(), d, ws, audit.Query{}, plan.LastID)
	if err != nil || next.Events != 1 || next.LastID != later {
		t.Fatalf("the next plan: %+v, %v", next, err)
	}
}

func TestAnExportIsCappedAndSaysThereIsMore(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('One')`)
	exec(t, d, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i <= ?)
		INSERT INTO audit_events (workspace_id, action) SELECT ?, 'space_created' FROM n`, audit.ExportMaxEvents, ws)

	plan, err := audit.PlanExport(context.Background(), d, ws, audit.Query{}, 0)
	if err != nil || plan.Events != audit.ExportMaxEvents || !plan.More {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	rest, err := audit.PlanExport(context.Background(), d, ws, audit.Query{}, plan.LastID)
	if err != nil || rest.Events != 1 || rest.More {
		t.Fatalf("rest = %+v, %v", rest, err)
	}
}

func TestAnExportsEventIsRecordedWithCountsOnly(t *testing.T) {
	d := open(t)
	ws := exec(t, d, `INSERT INTO workspaces (name) VALUES ('One')`)
	event(t, d, ws, 0, "2026-01-01T00:00:00.000Z", audit.SpaceCreated)
	plan, err := audit.PlanExport(context.Background(), d, ws, audit.Query{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(context.Background(), d, audit.Event{Workspace: ws, Action: audit.AuditExported, Details: plan.Details(true)}); err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(context.Background(), d, audit.Event{Workspace: ws, Action: audit.AuditExported, Details: audit.Details{"query": "actor=3"}}); err == nil {
		t.Fatal("an export event took a detail that is not a count or a time")
	}
}
