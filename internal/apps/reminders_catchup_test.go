package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

func (f *remindFX) catchUp(u *user) (schedule.Job, bool) {
	f.e.t.Helper()
	var owner int64
	if err := f.e.db.QueryRow(`SELECT min(id) FROM users`).Scan(&owner); err != nil {
		f.e.t.Fatal(err)
	}
	j, err := f.sch.Find(context.Background(), f.e.db, owner, KindReminderCatchUp, reminderCatchUpKey)
	if errors.Is(err, schedule.ErrNotFound) {
		return schedule.Job{}, false
	}
	if err != nil {
		f.e.t.Fatal(err)
	}
	return j, true
}

func (f *remindFX) wantCatchUp(u *user, state string, at time.Time) {
	f.e.t.Helper()
	j, ok := f.catchUp(u)
	if !ok || j.State != state || (state == schedule.StatePending && !j.RunAt.Equal(at)) {
		f.e.t.Fatalf("catch-up of user %d = %+v (found %v), want %s at %v", u.id, j, ok, state, at)
	}
}

func (f *remindFX) wantNoCatchUp(u *user) {
	f.e.t.Helper()
	if n := f.waits(u); n != 0 {
		f.e.t.Fatalf("user %d still has %d apps waiting for a reminder", u.id, n)
	}
}

func (f *remindFX) freeSlots(u *user, n int) {
	f.e.t.Helper()
	for i := range n {
		f.sql(`DELETE FROM scheduled_jobs WHERE user_id = ? AND kind = ? AND dedupe_key = ?`,
			u.id, string(KindRecordReminder), fmt.Sprintf("filler-%d", i))
	}
}

func (f *remindFX) jobCount(u *user, kind schedule.Kind) int {
	f.e.t.Helper()
	var n int
	if err := f.e.db.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE user_id = ? AND kind = ?`, u.id, string(kind)).Scan(&n); err != nil {
		f.e.t.Fatal(err)
	}
	return n
}

func catchUpFX(t *testing.T) *remindFX {
	t.Helper()
	return newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
}

func TestAReminderSkippedAtTheLimitIsPlacedByTheCatchUpOnceASlotFrees(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.wantNoJob(f.alice, id, "due")
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(reminderCatchUpEvery))

	f.run(start.Add(reminderCatchUpEvery))
	f.wantNoJob(f.alice, id, "due")
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(2*reminderCatchUpEvery))

	f.freeSlots(f.alice, 1)
	f.run(start.Add(2*reminderCatchUpEvery - time.Minute))
	f.wantNoJob(f.alice, id, "due")

	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoCatchUp(f.alice)

	f.run(utc(2030, time.January, 5, 9, 0))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices, want the reminder told once", n)
	}
}

func TestTheCatchUpHasItsOwnSlotWhenThePersonIsAtTheLimit(t *testing.T) {
	f := catchUpFX(t)
	f.fill(f.alice, schedule.MaxPerUser)
	for i := range 3 {
		f.insert(f.alice, map[string]any{"title": fmt.Sprint(i), "due": "2030-01-05"})
	}
	if n := f.jobCount(f.alice, KindReminderCatchUp); n != 0 {
		t.Fatalf("%d catch-up jobs of the person, want none: the sweep is the server's", n)
	}
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d catch-up sweeps, want one", n)
	}
	if n := f.jobCount(f.alice, KindRecordReminder); n != schedule.MaxPerUser {
		t.Fatalf("%d reminder jobs, want the limit %d", n, schedule.MaxPerUser)
	}
}

func TestAnEarlierCatchUpIsNotPostponedByLaterSkippedReminders(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	f.insert(f.alice, map[string]any{"title": "a", "due": "2030-01-05"})
	f.clock.set(start.Add(10 * time.Minute))
	f.insert(f.alice, map[string]any{"title": "b", "due": "2030-01-06"})
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(reminderCatchUpEvery))
}

func TestACatchUpKeepsTryingWhileAnyReminderWaitsAndPlacesEachOnce(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	first := f.insert(f.alice, map[string]any{"title": "a", "due": "2030-01-05"})
	second := f.insert(f.alice, map[string]any{"title": "b", "due": "2030-01-06"})

	f.freeSlots(f.alice, 1)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, first, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, second, "due")
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(2*reminderCatchUpEvery))
	placed, _ := f.job(f.alice, first, "due")

	f.freeSlots(f.alice, 2)
	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantJob(f.alice, second, "due", utc(2030, time.January, 6, 9, 0))
	f.wantNoCatchUp(f.alice)
	if again, _ := f.job(f.alice, first, "due"); again.ID != placed.ID || again.Revision != placed.Revision {
		t.Fatalf("the first reminder's job was placed again: before %+v, after %+v", placed, again)
	}

	sweep, ok := f.catchUp(f.alice)
	if !ok {
		t.Fatal("the sweep is missing")
	}
	if _, err := f.sch.Reschedule(context.Background(), f.e.db, schedule.Job{
		Kind: KindReminderCatchUp, UserID: sweep.UserID, WorkspaceID: sweep.WorkspaceID,
		DedupeKey: reminderCatchUpKey, RunAt: start.Add(3 * reminderCatchUpEvery), Every: reminderCatchUpEvery,
	}); err != nil {
		t.Fatal(err)
	}
	f.run(start.Add(3 * reminderCatchUpEvery))
	if again, _ := f.job(f.alice, first, "due"); again.ID != placed.ID || again.Revision != placed.Revision {
		t.Fatalf("a later catch-up placed the first reminder again: before %+v, after %+v", placed, again)
	}
	if n := f.jobCount(f.alice, KindRecordReminder); n != schedule.MaxPerUser {
		t.Fatalf("%d reminder jobs, want %d", n, schedule.MaxPerUser)
	}

	f.run(utc(2030, time.January, 6, 9, 0))
	if n := len(f.notices(f.alice)); n != 2 {
		t.Fatalf("%d notices, want one for each reminder", n)
	}
}

func TestTheCatchUpStopsWhenTheWaitingRecordIsDeletedOrNoLongerQualifies(t *testing.T) {
	t.Run("deleted", func(t *testing.T) {
		f := catchUpFX(t)
		start := f.clock.now()
		f.fill(f.alice, schedule.MaxPerUser)
		id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
		f.remove(f.alice, id)
		f.freeSlots(f.alice, 1)
		f.run(start.Add(reminderCatchUpEvery))
		f.wantNoJob(f.alice, id, "due")
		f.wantNoCatchUp(f.alice)
	})
	t.Run("its date is cleared", func(t *testing.T) {
		f := catchUpFX(t)
		start := f.clock.now()
		f.fill(f.alice, schedule.MaxPerUser)
		id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
		f.sql(`UPDATE app_rows SET data = json_remove(data, '$.due') WHERE id = ?`, id)
		f.run(start.Add(reminderCatchUpEvery))
		f.wantNoJob(f.alice, id, "due")
		f.wantNoCatchUp(f.alice)
	})
}

func TestTheCatchUpNeverPlacesAReminderOfARecordItsCreatorCanNoLongerRead(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.sql(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, f.shared.ID, f.alice.id)
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantNoJob(f.alice, id, "due")
	f.wantNoCatchUp(f.alice)
}

func TestTheCatchUpNeverPlacesAReminderOfAnArchivedApp(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.sql(`UPDATE apps SET archived_at = ? WHERE id = ?`, "2030-01-02T09:00:00.000Z", f.app.ID)
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantNoJob(f.alice, id, "due")
	f.wantNoCatchUp(f.alice)
}

func TestTheCatchUpOfADisabledPersonChangesNothingAndAnEnableStartsItAgain(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser-1)
	placed := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	waiting := f.insert(f.alice, map[string]any{"title": "tax", "due": "2030-01-06"})
	f.wantJob(f.alice, placed, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, waiting, "due")
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	f.freeSlots(f.alice, 1)

	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, placed, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, waiting, "due")
	if f.waits(f.alice) != 1 {
		t.Fatalf("%d waits, want the one kept while the account is disabled", f.waits(f.alice))
	}

	f.fill(f.alice, schedule.MaxPerUser-1)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	if f.waits(f.alice) != 1 {
		t.Fatalf("%d waits after enabling, want the one the sweep left", f.waits(f.alice))
	}
	f.resync()
	f.wantNoJob(f.alice, waiting, "due")
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(2*reminderCatchUpEvery))
	f.freeSlots(f.alice, 1)
	f.run(start.Add(2 * reminderCatchUpEvery))
	f.wantJob(f.alice, waiting, "due", utc(2030, time.January, 6, 9, 0))
}

func TestACatchUpOfOnePersonDoesNotTouchAnotherPersonsWaitingReminders(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser)
	f.fill(f.mallory, schedule.MaxPerUser)
	mine := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	theirs := f.insert(f.mallory, map[string]any{"title": "tax", "due": "2030-01-06"})
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(reminderCatchUpEvery))
	f.wantCatchUp(f.mallory, schedule.StatePending, start.Add(reminderCatchUpEvery))
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderCatchUp)); n != 1 {
		t.Fatalf("%d catch-up jobs, want the one sweep", n)
	}
	for _, other := range []*user{f.owner, f.bob} {
		if f.waits(other) != 0 {
			t.Fatalf("user %d has a wait though none of their reminders was skipped", other.id)
		}
	}

	f.freeSlots(f.alice, 1)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, mine, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.mallory, theirs, "due")
	f.wantNoJob(f.alice, theirs, "due")
	f.wantNoJob(f.mallory, mine, "due")
	f.wantCatchUp(f.mallory, schedule.StatePending, start.Add(2*reminderCatchUpEvery))
}

func TestAWholeAppSyncThatFindsThePersonAtTheLimitStartsTheCatchUp(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	f.fill(f.alice, schedule.MaxPerUser-1)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.wantNoCatchUp(f.alice)

	f.republish(remindDefinition(
		Reminder{Name: "due", Date: "due", Title: "{{title}}"},
		Reminder{Name: "second", Date: "due", Title: "{{title}}"},
	))
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, id, "second")
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(reminderCatchUpEvery))

	f.freeSlots(f.alice, 1)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, id, "second", utc(2030, time.January, 5, 9, 0))
	f.wantNoCatchUp(f.alice)
}

func TestAReminderPlacedByTheEndOfAWholeAppSyncStartsNoCatchUp(t *testing.T) {
	rule := func(status string) Reminder {
		return Reminder{Name: "due", Date: "due", Title: "{{title}}", Where: &Rule{Field: "status", Op: OpEq, Value: status}}
	}
	f := newRemindFX(t, rule("open"))
	first := f.insert(f.alice, map[string]any{"title": "a", "due": "2030-01-05", "status": "done"})
	second := f.insert(f.alice, map[string]any{"title": "b", "due": "2030-01-06", "status": "open"})
	f.fill(f.alice, schedule.MaxPerUser-1)

	f.republish(remindDefinition(rule("done")))
	f.wantJob(f.alice, first, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, second, "due")
	f.wantNoCatchUp(f.alice)
	if n := f.jobCount(f.alice, KindReminderCatchUp); n != 0 {
		t.Fatalf("%d catch-up jobs, want none: the retry at the end of the sync placed the reminder", n)
	}
}

func TestAReminderSkippedAtTheLimitDuringAGrantResyncIsPlacedByTheCatchUp(t *testing.T) {
	f := catchUpFX(t)
	start := f.clock.now()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))

	f.restrict()
	f.resync()
	f.wantNoJob(f.alice, id, "due")
	f.fill(f.alice, schedule.MaxPerUser)

	f.regain()
	f.resync()
	f.wantNoJob(f.alice, id, "due")
	if f.pendingResyncs() != 0 {
		t.Fatalf("%d re-sync requests left, want the walk finished", f.pendingResyncs())
	}
	f.wantCatchUp(f.alice, schedule.StatePending, start.Add(reminderCatchUpEvery))
	if n := f.count(`SELECT count(*) FROM app_reminder_catch_ups WHERE user_id = ?`, f.alice.id); n != 1 {
		t.Fatalf("%d waits recorded by the re-sync, want 1", n)
	}

	f.freeSlots(f.alice, 1)
	f.run(start.Add(reminderCatchUpEvery))
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoCatchUp(f.alice)
}
