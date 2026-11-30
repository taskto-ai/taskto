package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

func (f *remindFX) resyncJobRows() int {
	f.e.t.Helper()
	return f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindReminderResync))
}

func (f *remindFX) resyncJobOwner() int64 {
	f.e.t.Helper()
	return int64(f.count(`SELECT user_id FROM scheduled_jobs WHERE kind = ?`, string(KindReminderResync)))
}

func (f *remindFX) purgeAccount(id int64) {
	f.e.t.Helper()
	f.sql(`DELETE FROM spaces WHERE owner_id = ?`, id)
	f.sql(`DELETE FROM users WHERE id = ?`, id)
}

func TestAReminderAlreadyDueWhenTheGrantResyncRunsIsNotSentByIt(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.restrict()
	f.resync()
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})

	f.regain()
	f.clock.set(utc(2030, time.January, 8, 9, 1))
	f.resync()
	f.wantNoJob(f.alice, id, "due")
	f.resync()
	if n := len(f.notices(f.alice)); n != 0 {
		t.Fatalf("%d notices for a reminder that was already due when the re-sync ran, want none", n)
	}
}

func TestAReminderAlreadyDueWhenTheEnableResyncRunsIsNotSentByIt(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})

	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.clock.set(utc(2030, time.January, 8, 9, 1))
	f.resync()
	f.wantNoJob(f.alice, id, "due")
	if n := len(f.notices(f.alice)); n != 0 {
		t.Fatalf("%d notices for a reminder that was already due when the re-sync ran, want none", n)
	}
}

func TestALaterGrantOrEditNeverSuppressesAReminderThatIsStillToCome(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.restrict()
	f.resync()
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	due := utc(2030, time.January, 8, 9, 0)

	f.clock.set(due.Add(-time.Hour))
	f.regain()
	f.clock.set(due.Add(-30 * time.Minute))
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager), grant(f.mallory.id, access.AppDataManager, access.AppBuilder))
	f.wantNoJob(f.alice, id, "due")
	f.clock.set(due.Add(-10 * time.Minute))
	f.resync()
	f.wantJob(f.alice, id, "due", due)

	f.run(due.Add(time.Minute))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices for a reminder still to come when the re-sync ran, want 1", n)
	}
}

func TestATitleEditAfterAGrantPlacesTheFutureReminderAndTheResyncKeepsIt(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.restrict()
	f.resync()
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	due := utc(2030, time.January, 8, 9, 0)

	f.clock.set(due.Add(-time.Hour))
	f.regain()
	f.clock.set(due.Add(-30 * time.Minute))
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager), grant(f.mallory.id, access.AppDataManager, access.AppBuilder))
	f.edit(f.mallory, id, map[string]any{"title": "rent, again"})
	f.wantJob(f.alice, id, "due", due)
	f.clock.set(due.Add(-10 * time.Minute))
	f.resync()
	f.wantJob(f.alice, id, "due", due)

	f.run(due.Add(time.Minute))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices for a reminder placed by the edit and kept by the re-sync, want 1", n)
	}
}

func TestAReminderMadeEligibleBeforeItsDeadlineButResyncedAfterItIsNotSentWhateverChangedInBetween(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.restrict()
	f.resync()
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	due := utc(2030, time.January, 8, 9, 0)

	f.clock.set(due.Add(-time.Second))
	f.regain()
	f.clock.set(due.Add(time.Second))
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager), grant(f.mallory.id, access.AppDataManager, access.AppBuilder))
	f.resync()
	if n := len(f.notices(f.alice)); n != 0 {
		t.Fatalf("%d notices from a re-sync that ran after the deadline, want none", n)
	}
}

func TestAnEnableAndALateGrantOfTheAppAreNotSentByAResyncThatRunsAfterTheDeadline(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder), grant(f.mallory.id, access.AppDataManager, access.AppBuilder))
	f.resync()
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	due := utc(2030, time.January, 8, 9, 0)
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)

	f.clock.set(due.Add(-time.Second))
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.clock.set(due.Add(time.Second))
	full := []access.AppRole{access.AppBuilder, access.AppPublisher, access.AppDataManager}
	f.mustSetRoles(f.mallory, f.shared, f.app, grant(f.alice.id, full...), grant(f.mallory.id, access.AppDataManager, access.AppBuilder))
	f.resync()
	if n := len(f.notices(f.alice)); n != 0 {
		t.Fatalf("%d notices from a re-sync that ran after the deadline, want none", n)
	}
}

func TestPurgingTheAccountThatOwnsTheResyncJobHandsItOnAndOtherPeoplesRequestsGoOn(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.mallory, 3, "2030-01-05")
	f.regain()
	owner := f.resyncJobOwner()
	if f.pendingResyncs() != 1 || f.resyncJobs() != 1 {
		t.Fatalf("%d requests and %d jobs, want 1 and 1", f.pendingResyncs(), f.resyncJobs())
	}

	f.purgeAccount(owner)
	if f.resyncJobs() != 1 || f.resyncJobOwner() == owner {
		t.Fatalf("%d pending jobs, owned by %d after the owner %d was purged, want one with another owner", f.resyncJobs(), f.resyncJobOwner(), owner)
	}
	f.resync()
	if n := f.reminderJobs(f.mallory); n != 3 {
		t.Fatalf("%d reminders of the other person after the purge, want 3 without a restart", n)
	}
	if f.pendingResyncs() != 0 {
		t.Fatal("the request outlived its work")
	}
}

func TestAWorkerThatStoppedOnTheLastTryLeavesTheRequestToTheNextStart(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 3, "2030-01-05")
	f.regain()
	f.sql(`UPDATE scheduled_jobs SET state = 'running', attempts = 5, lease_until = '2030-01-02T08:00:00.000Z' WHERE kind = ?`, string(KindReminderResync))

	s := f.restart()
	if err := s.ReconcileReminderResyncs(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.sched.RunDue(context.Background())
	if n := f.reminderJobs(f.alice); n != 3 || f.pendingResyncs() != 0 {
		t.Fatalf("%d reminders and %d requests after a start that followed a crash on the last try, want 3 and none", n, f.pendingResyncs())
	}
}

func TestTwoPeopleChangingGrantsMakeOneResyncJobBetweenThem(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder), grant(f.mallory.id, access.AppBuilder))
	f.mustSetRoles(f.mallory, f.shared, f.app, grant(f.alice.id, access.AppBuilder, access.AppDataManager), grant(f.mallory.id, access.AppBuilder))
	if n := f.resyncJobRows(); n != 1 {
		t.Fatalf("%d resync jobs after two people changed the grants of one app, want 1", n)
	}
	if n := f.pendingResyncs(); n != 1 {
		t.Fatalf("%d requests for one app, want 1", n)
	}
}

func TestAnEnableOfAMemberOfManyWorkspacesIsNeverRefusedForWantOfRoomInTheQueue(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	for i := range schedule.MaxServerPerUser + 4 {
		var ws int64
		if err := f.e.db.QueryRow(`INSERT INTO workspaces (name) VALUES (?) RETURNING id`, fmt.Sprintf("More %d", i)).Scan(&ws); err != nil {
			t.Fatal(err)
		}
		f.sql(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, ws, f.owner.id)
		f.sql(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, f.alice.id)
	}
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	if n := f.resyncJobRows(); n != 1 {
		t.Fatalf("%d resync jobs for an enable across %d workspaces, want 1", n, schedule.MaxServerPerUser+5)
	}
}

func TestAResyncThatWasSupersededWhileItRanWritesNothing(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 3, "2030-01-05")
	f.regain()

	sch := schedule.New(f.e.db, f.e.s.access, schedule.Options{Clock: f.clock.now})
	if err := sch.Register(KindRecordReminder, f.e.s.remindRecord); err != nil {
		t.Fatal(err)
	}
	var placed, left []int
	superseded := false
	err := sch.RegisterServer(KindReminderResync, func(ctx context.Context, job schedule.Job) error {
		if !superseded {
			superseded = true
			f.regain()
		}
		err := f.e.s.resyncReminders(ctx, job)
		if len(placed) == 0 {
			placed, left = append(placed, f.reminderJobs(f.alice)), append(left, f.pendingResyncs())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	f.e.s.WithScheduler(sch)
	f.sch = sch

	f.resync()
	if len(placed) == 0 || placed[0] != 0 || left[0] != 1 {
		t.Fatalf("the superseded claim left %v reminders placed and %v requests, want 0 and 1", placed, left)
	}
	if n := f.reminderJobs(f.alice); n != 3 || f.pendingResyncs() != 0 {
		t.Fatalf("%d reminders and %d requests after the replacement ran, want 3 and none", n, f.pendingResyncs())
	}
}
