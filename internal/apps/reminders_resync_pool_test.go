package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

func TestAFullServerPoolOnTheResyncOwnerNeverFailsAGrantOrAnEnable(t *testing.T) {
	f := catchUpFX(t)
	var schedulerOwner int64
	if err := f.e.db.QueryRow("SELECT min(id) FROM users").Scan(&schedulerOwner); err != nil || schedulerOwner != f.owner.id {
		t.Fatalf("scheduler owner = %d, want %d, err %v", schedulerOwner, f.owner.id, err)
	}
	regular := f.addApp(f.owner, f.shared)
	for i := range schedule.MaxPerUser {
		f.insertIn(f.owner, regular, f.dueRow(fmt.Sprintf("regular reminder %d", i), 5))
	}
	if got := f.jobCount(f.owner, KindRecordReminder); got != schedule.MaxPerUser {
		t.Fatalf("%d record reminder jobs, want %d", got, schedule.MaxPerUser)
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
		id := f.insertIn(f.owner, a, f.dueRow("waiting", 5))
		f.wantPlaced(f.owner, a, id, false)
	}
	if got := f.waits(f.owner); got != schedule.MaxServerPerUser {
		t.Fatalf("%d waits, want %d", got, schedule.MaxServerPerUser)
	}
	f.wantCatchUpInState(f.owner, f.ws)
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d catch-up jobs, want the one sweep", n)
	}
	f.insert(f.alice, f.dueRow("unrelated reminder", 5))

	resynced := func(t *testing.T) {
		t.Helper()
		if got := f.jobCount(f.owner, KindReminderResync); got != 1 {
			t.Fatalf("%d re-sync jobs, want 1", got)
		}
		f.sch.RunDue(context.Background())
		var left int
		if err := f.e.db.QueryRow("SELECT count(*) FROM app_reminder_resyncs").Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d re-sync requests left after one worker pass, err %v", left, err)
		}
	}
	t.Run("grant", func(t *testing.T) {
		r := f.setRoles(f.alice, f.shared, f.app,
			grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
			grant(f.mallory.id, access.AppDataManager),
		)
		if r.Code != http.StatusOK {
			t.Fatalf("grant change returned %d, want 200: %s", r.Code, r.Body)
		}
		resynced(t)
	})
	t.Run("enable", func(t *testing.T) {
		member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
		r := f.owner.do(http.MethodPost, member+"disable", nil)
		if r.Code != http.StatusNoContent {
			t.Fatalf("disable returned %d, want 204: %s", r.Code, r.Body)
		}
		r = f.owner.do(http.MethodPost, member+"enable", nil)
		if r.Code != http.StatusNoContent {
			t.Fatalf("enable returned %d, want 204: %s", r.Code, r.Body)
		}
		resynced(t)
	})
}

func (f *remindFX) wantCatchUpInState(u *user, workspace int64) {
	f.e.t.Helper()
	j, ok := f.catchUpIn(u, workspace)
	if !ok || j.State != schedule.StatePending {
		f.e.t.Fatalf("catch-up in workspace %d = %+v (found %v), want pending", workspace, j, ok)
	}
}
