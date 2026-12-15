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
	return newAroundCatchUpFX(t, before, nil)
}

func newAroundCatchUpFX(t *testing.T, before, after func(*remindFX, schedule.Job)) *remindFX {
	t.Helper()
	w := newWorld(t)
	clock := &remindClock{t: utc(2030, time.January, 2, 9, 0)}
	sch := schedule.New(w.e.db, w.e.s.access, schedule.Options{Clock: clock.now})
	f := &remindFX{world: w, clock: clock, sch: sch}
	if err := sch.Register(KindRecordReminder, w.e.s.remindRecord); err != nil {
		t.Fatal(err)
	}
	err := sch.RegisterReserved(KindReminderCatchUp, func(ctx context.Context, job schedule.Job) error {
		if before != nil {
			before(f, job)
		}
		err := w.e.s.catchUpReminders(ctx, job)
		if after != nil {
			after(f, job)
		}
		return err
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
	if err := f.e.db.QueryRow(`SELECT max(id) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, a.app.ID).Scan(&id); err != nil {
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
	return f.catchUp(u)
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

func (f *remindFX) poisonWaitOf(a catchUpApp) {
	f.e.t.Helper()
	f.sql(fmt.Sprintf(`CREATE TRIGGER poison BEFORE DELETE ON app_reminder_catch_ups WHEN OLD.app_id = %d
		BEGIN SELECT RAISE(ABORT, 'the wait of this app does not commit'); END`, a.app.ID))
}

func (f *remindFX) topUp(u *user) {
	f.e.t.Helper()
	for i := 0; ; i++ {
		_, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: KindRecordReminder, UserID: u.id, WorkspaceID: f.ws, SpaceID: f.shared.ID,
			DedupeKey: fmt.Sprintf("top-%d", i), Payload: []byte(`{"app":0,"row":0,"name":"x"}`), RunAt: utc(2031, time.January, 5, 9, 0),
		})
		if errors.Is(err, schedule.ErrTooMany) {
			return
		}
		if err != nil {
			f.e.t.Fatal(err)
		}
	}
}

func TestACatchUpRetriedAfterAFailureKeepsWhatItFinishedAndWalksNoAppAgain(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	first := catchUpApp{space: f.shared, app: f.app}
	second := f.addApp(f.alice, f.shared)
	f.fill(f.alice, schedule.MaxPerUser)
	a1 := f.insertIn(f.alice, first, f.dueRow("a1", 5))
	b1 := f.insertIn(f.alice, second, f.dueRow("b1", 7))
	f.poisonWaitOf(second)
	f.freeSlots(f.alice, 2)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, first, a1, true)
	f.wantPlaced(f.alice, second, b1, false)
	if f.waits(f.alice) != 1 {
		t.Fatalf("%d waits, want only the one of the app whose transaction did not commit", f.waits(f.alice))
	}
	placed, _ := f.jobIn(f.alice, first, a1)

	f.sql(`DROP TRIGGER poison`)
	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantPlaced(f.alice, second, b1, true)
	if again, _ := f.jobIn(f.alice, first, a1); again.ID != placed.ID || again.Revision != placed.Revision {
		t.Fatalf("the finished app was walked again: before %+v, after %+v", placed, again)
	}
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestARetryNeverForgetsAWaitCreatedInAnAppItHadAlreadyFinished(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	first := catchUpApp{space: f.shared, app: f.app}
	second := f.addApp(f.alice, f.shared)
	f.fill(f.alice, schedule.MaxPerUser)
	a1 := f.insertIn(f.alice, first, f.dueRow("a1", 5))
	b1 := f.insertIn(f.alice, second, f.dueRow("b1", 6))
	f.poisonWaitOf(second)
	f.freeSlots(f.alice, 2)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, first, a1, true)
	f.wantPlaced(f.alice, second, b1, false)

	f.topUp(f.alice)
	a2 := f.insertIn(f.alice, first, f.dueRow("a2", 8))
	f.wantPlaced(f.alice, first, a2, false)
	if f.waits(f.alice) != 2 {
		t.Fatalf("%d waits, want one for each app", f.waits(f.alice))
	}

	f.sql(`DROP TRIGGER poison`)
	f.freeSlots(f.alice, 3)
	f.sql(`DELETE FROM scheduled_jobs WHERE user_id = ? AND kind = ? AND dedupe_key GLOB 'top-*'`, f.alice.id, string(KindRecordReminder))
	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantPlaced(f.alice, first, a2, true)
	f.wantPlaced(f.alice, second, b1, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestACatchUpWhoseClaimWasSupersededWritesNothing(t *testing.T) {
	bumped := false
	f := newHookedCatchUpFX(t, func(f *remindFX, job schedule.Job) {
		if !bumped {
			bumped = true
			f.sql(`UPDATE scheduled_jobs SET lease = lease + 1 WHERE id = ?`, job.ID)
			f.freeSlots(f.alice, 1)
		}
	})
	start := f.clock.now()
	mine := catchUpApp{space: f.shared, app: f.app}
	f.fill(f.alice, schedule.MaxPerUser)
	first := f.insertIn(f.alice, mine, f.dueRow("first", 5))

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, mine, first, false)

	f.run(start.Add(reminderCatchUpEvery + 2*time.Minute))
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
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d catch-up jobs for waits in two workspaces, want the one sweep", n)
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
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d catch-up jobs while the server pool is full, want the one sweep", n)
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

func TestAWaitRecordedWhileACatchUpRunsIsServedByThatRun(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there := f.inSecondWorkspace(f.alice)
	f.fill(f.alice, schedule.MaxPerUser)
	a := f.insertIn(f.alice, here, f.dueRow("here", 5))
	b := f.insertIn(f.alice, there, f.dueRow("there", 6))
	f.sql(`DELETE FROM app_reminder_catch_ups WHERE app_id = ?`, there.app.ID)
	f.sql(fmt.Sprintf(`CREATE TRIGGER late AFTER DELETE ON app_reminder_catch_ups WHEN OLD.app_id = %d
		BEGIN INSERT INTO app_reminder_catch_ups (user_id, workspace_id, app_id) VALUES (%d, %d, %d); END`,
		here.app.ID, f.alice.id, f.other, there.app.ID))

	f.freeSlots(f.alice, 2)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, here, a, true)
	f.wantPlaced(f.alice, there, b, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestAWaitRecordedAfterTheCatchUpsLastCheckAndBeforeItSettlesIsStillServed(t *testing.T) {
	var there catchUpApp
	var b int64
	late := false
	f := newAroundCatchUpFX(t, nil, func(f *remindFX, _ schedule.Job) {
		if late {
			return
		}
		late = true
		b = f.insertIn(f.alice, there, f.dueRow("there", 6))
	})
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there = f.inSecondWorkspace(f.alice)
	f.fill(f.alice, schedule.MaxPerUser)
	f.insertIn(f.alice, here, f.dueRow("here", 5))
	for i := range schedule.MaxServerPerUser - 1 {
		if _, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: kindTestFiller, UserID: f.alice.id, WorkspaceID: f.ws, DedupeKey: fmt.Sprintf("server-filler-%d", i),
			RunAt: utc(2031, time.January, 5, 9, 0),
		}); err != nil {
			t.Fatalf("server filler %d: %v", i, err)
		}
	}
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, there, b, false)
	if j, ok := f.catchUpIn(f.alice, f.ws); !ok || j.State != schedule.StatePending || !j.RunAt.Equal(start.Add(2*reminderCatchUpEvery)) {
		t.Fatalf("catch-up = %+v (found %v), want the run that was settling re-armed for %v", j, ok, start.Add(2*reminderCatchUpEvery))
	}

	f.freeSlots(f.alice, 3)
	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantPlaced(f.alice, there, b, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestOneFailingWorkspaceDoesNotSpendTheOtherWorkspacesAttempts(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there := f.inSecondWorkspace(f.alice)
	f.fill(f.alice, schedule.MaxPerUser)
	a := f.insertIn(f.alice, here, f.dueRow("here", 5))
	b := f.insertIn(f.alice, there, f.dueRow("there", 6))
	f.poisonWaitOf(there)
	f.freeSlots(f.alice, 2)

	for i := 1; i <= 8; i++ {
		f.run(start.Add(time.Duration(i) * reminderCatchUpEvery))
		j, ok := f.catchUpIn(f.alice, f.ws)
		if !ok || j.State != schedule.StatePending {
			t.Fatalf("after run %d the healthy workspace's catch-up = %+v (found %v), want it waiting again", i, j, ok)
		}
	}
	f.wantPlaced(f.alice, here, a, true)
	f.wantPlaced(f.alice, there, b, false)

	f.sql(`DROP TRIGGER poison`)
	f.run(start.Add(9 * reminderCatchUpEvery))
	f.wantPlaced(f.alice, there, b, true)
	if f.waits(f.alice) != 0 {
		t.Fatalf("%d waits left, want none", f.waits(f.alice))
	}
}

func TestACatchUpWithOneFreeSlotPlacesTheEarlierWorkspaceFirst(t *testing.T) {
	f := newHookedCatchUpFX(t, nil)
	start := f.clock.now()
	here := catchUpApp{space: f.shared, app: f.app}
	there := f.inSecondWorkspace(f.alice)
	first, second := here, there
	if there.space.WorkspaceID < here.space.WorkspaceID {
		first, second = there, here
	}
	f.fill(f.alice, schedule.MaxPerUser)
	placed := f.insertIn(f.alice, first, f.dueRow("first", 5))
	waiting := f.insertIn(f.alice, second, f.dueRow("second", 6))
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.alice, first, placed, true)
	f.wantPlaced(f.alice, second, waiting, false)
}

func TestRemovingTheMembershipThatCarriedTheLastCatchUpStillPlacesTheOtherWorkspace(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	if err := f.sch.RegisterServer(kindTestFiller, func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	here := f.addApp(f.owner, f.shared)
	f.fill(f.owner, schedule.MaxPerUser)
	if id := f.insertIn(f.owner, here, f.dueRow("here", 5)); id == 0 {
		t.Fatal("the waiting record was not stored")
	}
	for i := 0; ; i++ {
		_, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: kindTestFiller, UserID: f.owner.id, WorkspaceID: f.ws,
			DedupeKey: fmt.Sprintf("server-filler-%d", i), RunAt: utc(2031, time.January, 5, 9, 0),
		})
		if errors.Is(err, schedule.ErrTooMany) {
			break
		}
		if err != nil {
			t.Fatalf("server filler %d: %v", i, err)
		}
	}
	f.sql(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, f.other, f.owner.id)
	f.e.addMember(f.stranger, f.otherShared, f.owner, access.RoleEditor)
	there := f.addApp(f.owner, f.otherShared)
	missed := f.insertIn(f.owner, there, f.dueRow("there", 6))
	f.wantPlaced(f.owner, there, missed, false)
	f.sql(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, f.ws, f.owner.id)
	if f.waits(f.owner) != 1 {
		t.Fatalf("%d waits after leaving the workspace of the last live catch-up, want the one in the workspace still held", f.waits(f.owner))
	}
	f.run(start.Add(reminderCatchUpEvery))
	f.wantPlaced(f.owner, there, missed, true)
}

func TestAReminderStillWaitingAfterServerJobsHaveFailedIsPlacedWithinOneInterval(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	if err := f.sch.RegisterServer(kindTestFiller, func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for i := range schedule.MaxServerPerUser {
		if _, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: kindTestFiller, UserID: f.alice.id, WorkspaceID: f.ws,
			DedupeKey: fmt.Sprintf("server-filler-%d", i), RunAt: utc(2031, time.January, 5, 9, 0),
		}); err != nil {
			t.Fatalf("server filler %d: %v", i, err)
		}
	}
	f.fill(f.alice, schedule.MaxPerUser)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.wantNoJob(f.alice, id, "due")
	f.sql(`UPDATE scheduled_jobs SET state = 'failed', attempts = 5, done_at = updated_at WHERE user_id = ? AND kind = ?`,
		f.alice.id, string(kindTestFiller))
	f.sql(`DELETE FROM scheduled_jobs WHERE user_id = ? AND kind = ? AND dedupe_key = ?`,
		f.alice.id, string(kindTestFiller), "server-filler-0")
	f.freeSlots(f.alice, 1)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
}
