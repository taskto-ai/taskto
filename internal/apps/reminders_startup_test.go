package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
)

func TestStartupRestoresBoardReminderAlongsidePendingResync(t *testing.T) {
	f := catchUpFX(t)
	ctx := context.Background()
	f.zone(f.owner, "UTC")

	reservations := f.addApp(f.owner, f.shared)
	var recordIDs []int64
	for i := range schedule.MaxPerUser {
		recordIDs = append(recordIDs, f.insertIn(f.owner, reservations, f.dueRow(fmt.Sprintf("ordinary %d", i), 5)))
	}
	for i := range schedule.MaxServerPerUser {
		space := f.shared
		if i > 0 {
			var workspace int64
			if err := f.e.db.QueryRow("INSERT INTO workspaces (name) VALUES (?) RETURNING id", fmt.Sprintf("Workspace %d", i)).Scan(&workspace); err != nil {
				t.Fatal(err)
			}
			f.sql("INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')", workspace, f.owner.id)
			space = f.e.createShared(f.owner, workspace, "Reminders")
		}
		a := f.addApp(f.owner, space)
		f.insertIn(f.owner, a, f.dueRow("waiting", 5))
		j, ok := f.catchUpIn(f.owner, space.WorkspaceID)
		if !ok || j.State != schedule.StatePending {
			t.Fatalf("workspace %d catch-up = %+v, found %v", space.WorkspaceID, j, ok)
		}
	}

	boardSvc := boards.New(f.e.db, f.e.s.access)
	if err := boardSvc.EnableReminders(f.sch); err != nil {
		t.Fatal(err)
	}
	actor := boards.Actor{UserID: f.owner.id}
	board, err := boardSvc.CreateBoard(ctx, actor, f.shared.ID, "Board")
	if err != nil {
		t.Fatal(err)
	}
	due := "2030-01-02"
	card, err := boardSvc.CreateCard(ctx, actor, f.shared.ID, board.ID, boards.NewCard{
		Title:    "Overdue notice expected",
		Due:      &due,
		Assignee: &boards.Assignee{Kind: boards.AssignUser, ID: f.owner.id},
	})
	if err != nil {
		t.Fatal(err)
	}
	overdueJobs := func() int {
		return f.count("SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND dedupe_key = ?", string(boards.KindOverdue), fmt.Sprintf("card:%d", card.ID))
	}
	if n := overdueJobs(); n != 0 {
		t.Fatalf("card had %d overdue jobs despite its assignee already being at the cap", n)
	}
	for _, id := range recordIDs[:schedule.MaxServerPerUser+1] {
		expect(t, f.owner.do(http.MethodPost, appPath(reservations.space, reservations.app.ID, "/actions"),
			action(reservations.app, "remove", map[string]any{"id": id})), http.StatusOK)
	}
	if n := f.jobCount(f.owner, KindRecordReminder); n != 983 {
		t.Fatalf("%d ordinary jobs after freeing slots, want 983", n)
	}
	if n := f.count("SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'", string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d pending catch-up sweeps, want 1", n)
	}
	if f.waits(f.owner) != schedule.MaxServerPerUser {
		t.Fatalf("%d waits, want %d", f.waits(f.owner), schedule.MaxServerPerUser)
	}

	f.insert(f.alice, f.dueRow("other person's reminder", 5))
	r := f.setRoles(f.alice, f.shared, f.app,
		grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
		grant(f.mallory.id, access.AppDataManager),
	)
	switch r.Code {
	case http.StatusOK:
		if f.resyncJobs() != 1 || f.pendingResyncs() != 1 {
			t.Fatalf("after granted: %d jobs and %d requests, want one each", f.resyncJobs(), f.pendingResyncs())
		}
	case http.StatusInternalServerError:
		if f.resyncJobs() != 0 || f.pendingResyncs() != 0 {
			t.Fatalf("after rejected grant: %d jobs and %d requests, want zero each", f.resyncJobs(), f.pendingResyncs())
		}
	default:
		t.Fatalf("grant status %d: %s", r.Code, r.Body)
	}
	t.Logf("grant status %d; queued re-syncs %d", r.Code, f.resyncJobs())

	scheduler := schedule.New(f.e.db, f.e.s.access, schedule.Options{Clock: f.clock.now})
	boardSvc = boards.New(f.e.db, f.e.s.access)
	if err := boardSvc.EnableReminders(scheduler); err != nil {
		t.Fatal(err)
	}
	appSvc := New(f.e.db, f.e.s.access)
	if err := appSvc.EnableReminders(scheduler); err != nil {
		t.Fatal(err)
	}
	if err := boardSvc.ReconcileReminders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := appSvc.ReconcileReminderResyncs(ctx); err != nil {
		t.Fatal(err)
	}
	jobsAfterStart := overdueJobs()
	scheduler.RunDue(ctx)
	if f.pendingResyncs() != 0 {
		t.Fatal("re-sync still pending after one pass")
	}
	f.clock.set(utc(2030, time.January, 3, 8, 0))
	scheduler.RunDue(ctx)
	notices := f.count("SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?", f.owner.id, notifications.KindCardOverdue)
	if jobsAfterStart != 1 || notices != 1 {
		t.Fatalf("startup restored %d card overdue jobs and the worker delivered %d notices, want one of each", jobsAfterStart, notices)
	}
	t.Logf("startup restored %d card overdue job and the worker delivered %d notice", jobsAfterStart, notices)
}
