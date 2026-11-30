package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

const kindTestFiller schedule.Kind = "test.server-filler"

func newHookedCatchUpFX(t *testing.T, before func(*remindFX, schedule.Job)) *remindFX {
	t.Helper()
	w := newWorld(t)
	clock := &remindClock{t: utc(2030, time.January, 2, 9, 0)}
	sch := schedule.New(w.e.db, w.e.s.access, schedule.Options{Clock: clock.now})
	f := &remindFX{world: w, clock: clock, sch: sch}
	if err := sch.Register(KindRecordReminder, w.e.s.remindRecord); err != nil {
		t.Fatal(err)
	}
	err := sch.RegisterServer(KindReminderCatchUp, func(ctx context.Context, job schedule.Job) error {
		if before != nil {
			before(f, job)
		}
		return w.e.s.catchUpReminders(ctx, job)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.RegisterServer(kindTestFiller, func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	w.e.s.WithScheduler(sch)
	w.e.accounts.OnMemberEnabled(w.e.s.SyncUserReminders)
	w.e.addMember(w.owner, w.shared, w.mallory, access.RoleEditor)
	f.app = f.addApp(w.alice, w.shared).app
	return f
}

type catchUpApp struct {
	space access.Space
	app   App
}

func (f *remindFX) addApp(owner *user, space access.Space) catchUpApp {
	f.e.t.Helper()
	rec := owner.do(http.MethodPost, appsPath(space, ""), map[string]any{
		"name": "More dues", "definition": remindDefinition(Reminder{Name: "due", Date: "due", Title: "{{title}}"}),
	})
	expect(f.e.t, rec, http.StatusCreated)
	return catchUpApp{space: space, app: f.publish(owner, space, decode[App](f.e.t, rec))}
}

func (f *remindFX) insertIn(u *user, a catchUpApp, fields map[string]any) int64 {
	f.e.t.Helper()
	expect(f.e.t, u.do(http.MethodPost, appPath(a.space, a.app.ID, "/actions"), action(a.app, "add", fields)), http.StatusOK)
	var id int64
	if err := f.e.db.QueryRow(`SELECT max(id) FROM app_rows WHERE app_id = ?`, a.app.ID).Scan(&id); err != nil {
		f.e.t.Fatal(err)
	}
	return id
}

func (f *remindFX) jobIn(u *user, a catchUpApp, id int64) (schedule.Job, bool) {
	f.e.t.Helper()
	j, err := f.sch.Find(context.Background(), f.e.db, u.id, KindRecordReminder, reminderKey(a.app.ID, id, "due"))
	if errors.Is(err, schedule.ErrNotFound) {
		return schedule.Job{}, false
	}
	if err != nil {
		f.e.t.Fatal(err)
	}
	return j, true
}

func (f *remindFX) wantPlaced(u *user, a catchUpApp, id int64, placed bool) {
	f.e.t.Helper()
	if _, ok := f.jobIn(u, a, id); ok != placed {
		f.e.t.Fatalf("record %d of app %d has a reminder job: %v, want %v", id, a.app.ID, ok, placed)
	}
}

func (f *remindFX) catchUpIn(u *user, workspaceID int64) (schedule.Job, bool) {
	f.e.t.Helper()
	j, err := f.sch.Find(context.Background(), f.e.db, u.id, KindReminderCatchUp, reminderCatchUpKey(workspaceID))
	if errors.Is(err, schedule.ErrNotFound) {
		return schedule.Job{}, false
	}
	if err != nil {
		f.e.t.Fatal(err)
	}
	return j, true
}

func (f *remindFX) waits(u *user) int {
	f.e.t.Helper()
	var n int
	if err := f.e.db.QueryRow(`SELECT count(*) FROM app_reminder_catch_ups WHERE user_id = ?`, u.id).Scan(&n); err != nil {
		f.e.t.Fatal(err)
	}
	return n
}

func (f *remindFX) inSecondWorkspace(u *user) catchUpApp {
	f.e.t.Helper()
	f.sql(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, f.other, u.id)
	f.e.addMember(f.stranger, f.otherShared, u, access.RoleEditor)
	return f.addApp(u, f.otherShared)
}

func (f *remindFX) dueRow(title string, day int) map[string]any {
	return map[string]any{"title": title, "due": fmt.Sprintf("2030-01-%02d", day)}
}

func TestACatchUpRetriedAfterAFailureResumesAfterTheLastAppItFinished(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	first := catchUpApp{space: f.shared, app: f.app}
	second := f.addApp(f.alice, f.shared)
	f.fill(f.alice, schedule.MaxPerUser)
	a1 := f.insertIn(f.alice, first, f.dueRow("a1", 5))
	a2 := f.insertIn(f.alice, first, f.dueRow("a2", 6))
	b1 := f.insertIn(f.alice, second, f.dueRow("b1", 7))
	f.sql(fmt.Sprintf(`CREATE TRIGGER poison BEFORE UPDATE OF payload ON scheduled_jobs WHEN json_extract(NEW.payload, '$.app') = %d
		BEGIN SELECT RAISE(ABORT, 'the second app does not commit'); END`, second.app.ID))
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, first, a1, true)
	f.wantPlaced(f.alice, first, a2, false)
	f.wantPlaced(f.alice, second, b1, false)

	f.sql(`DROP TRIGGER poison`)
	f.freeSlots(f.alice, 2)
	f.run(start.Add(reminderCatchUpEvery + time.Minute))
	f.wantPlaced(f.alice, second, b1, true)
	f.wantPlaced(f.alice, first, a2, false)
	if f.waits(f.alice) != 1 {
		t.Fatalf("%d waits, want the one of the app that was not walked again", f.waits(f.alice))
	}
	if j, ok := f.catchUpIn(f.alice, f.ws); !ok || j.State != schedule.StatePending {
		t.Fatalf("catch-up = %+v (found %v), want it waiting again for the skipped record", j, ok)
	}
}

func TestACatchUpWhoseClaimWasSupersededWritesNothing(t *testing.T) {
	var late int64
	f := newHookedCatchUpFX(t, func(f *remindFX, job schedule.Job) {
		if late == 0 {
			late = f.insertIn(f.alice, catchUpApp{space: f.shared, app: f.app}, f.dueRow("late", 9))
			f.freeSlots(f.alice, 1)
		}
	})
	start := f.clock.now()
	mine := catchUpApp{space: f.shared, app: f.app}
	f.fill(f.alice, schedule.MaxPerUser)
	first := f.insertIn(f.alice, mine, f.dueRow("first", 5))

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, mine, first, false)
	f.wantPlaced(f.alice, mine, late, false)
	if j, ok := f.catchUpIn(f.alice, f.ws); !ok || j.State != schedule.StatePending {
		t.Fatalf("catch-up = %+v (found %v), want the new one that replaced it waiting", j, ok)
	}

	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantPlaced(f.alice, mine, first, true)
}

func TestACatchUpOfAPersonDisabledAfterItWasTakenCancelsAndSchedulesNothing(t *testing.T) {
	disabled := false
	f := newHookedCatchUpFX(t, func(f *remindFX, _ schedule.Job) {
		if !disabled {
			disabled = true
			expect(f.e.t, f.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/disable", f.ws, f.alice.id), nil), http.StatusNoContent)
		}
	})
	start := f.clock.now()
	mine := catchUpApp{space: f.shared, app: f.app}
	f.fill(f.alice, schedule.MaxPerUser-1)
	placed := f.insertIn(f.alice, mine, f.dueRow("placed", 5))
	waiting := f.insertIn(f.alice, mine, f.dueRow("waiting", 6))
	f.wantPlaced(f.alice, mine, placed, true)
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, mine, placed, true)
	f.wantPlaced(f.alice, mine, waiting, false)
	if f.waits(f.alice) != 1 {
		t.Fatalf("%d waits, want the wait kept for when the account is enabled", f.waits(f.alice))
	}
}

func TestAPersonInTwoWorkspacesHasACatchUpInEachAndBothPlaceTheirReminders(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there := f.inSecondWorkspace(f.alice)
	f.fill(f.alice, schedule.MaxPerUser)
	a := f.insertIn(f.alice, here, f.dueRow("here", 5))
	b := f.insertIn(f.alice, there, f.dueRow("there", 6))
	if n := f.jobCount(f.alice, KindReminderCatchUp); n != 2 {
		t.Fatalf("%d catch-up jobs for a person waiting in two workspaces, want one in each", n)
	}
	for _, ws := range []int64{f.ws, f.other} {
		if _, ok := f.catchUpIn(f.alice, ws); !ok {
			t.Fatalf("no catch-up in workspace %d", ws)
		}
	}

	f.freeSlots(f.alice, 2)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, here, a, true)
	f.wantPlaced(f.alice, there, b, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestAWaitThatCouldNotQueueItsCatchUpIsServedByAnotherCatchUpOfThePerson(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there := f.inSecondWorkspace(f.alice)
	f.fill(f.alice, schedule.MaxPerUser)
	a := f.insertIn(f.alice, here, f.dueRow("here", 5))
	for i := range schedule.MaxServerPerUser - 1 {
		if _, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: kindTestFiller, UserID: f.alice.id, WorkspaceID: f.ws, DedupeKey: fmt.Sprintf("server-filler-%d", i),
			RunAt: utc(2031, time.January, 5, 9, 0),
		}); err != nil {
			t.Fatalf("server filler %d: %v", i, err)
		}
	}
	b := f.insertIn(f.alice, there, f.dueRow("there", 6))
	if _, ok := f.catchUpIn(f.alice, f.other); ok {
		t.Fatal("the second workspace has a catch-up though the person's server jobs were all taken")
	}
	if f.waits(f.alice) != 2 {
		t.Fatalf("%d waits, want one for each workspace though only one catch-up could be queued", f.waits(f.alice))
	}

	f.freeSlots(f.alice, 2)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, here, a, true)
	f.wantPlaced(f.alice, there, b, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}
