package apps

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
)

func TestOneRequestThatCannotBeDoneNeitherUsesUpTheSharedJobsTriesNorStrandsAnotherWorkspace(t *testing.T) {
	oldRun := resyncRunBatches
	resyncRunBatches = 3
	t.Cleanup(func() { resyncRunBatches = oldRun })
	r := dueRemindDefinition()
	f := newRemindFX(t, r)
	f.restrict()
	for range 8 {
		app := f.createFrom(f.alice, f.shared, remindDefinition(r))
		f.sql(`INSERT INTO app_rows (app_id, data, created_by, updated_by)
			VALUES (?, '{"title":"one","due":"2030-01-05"}', ?, ?)`, app.ID, f.alice.id, f.alice.id)
	}
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.sql(`UPDATE apps SET definition = '{"components":"unreadable"}' WHERE id = ?`, f.app.ID)

	theirs := f.createFrom(f.stranger, f.otherShared, remindDefinition(r))
	f.sql(`INSERT INTO app_rows (app_id, data, created_by, updated_by)
		VALUES (?, '{"title":"other workspace","due":"2030-01-05"}', ?, ?)`, theirs.ID, f.stranger.id, f.stranger.id)
	f.mustSetRoles(f.stranger, f.otherShared, theirs, grant(f.stranger.id, access.AppBuilder, access.AppPublisher, access.AppDataManager))

	for range 7 {
		f.run(f.clock.now().Add(time.Minute))
	}
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ?`, string(KindRecordReminder), f.stranger.id); n != 1 {
		t.Fatalf("the other workspace has %d reminders, want 1 placed past the request that cannot be done", n)
	}
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ?`, string(KindRecordReminder), f.alice.id); n != 8 {
		t.Fatalf("the person has %d reminders, want the 8 of the apps that can be read", n)
	}
	if n := f.pendingResyncs(); n != 0 {
		t.Fatalf("%d requests left, want the broken one set aside after its tries and the rest done", n)
	}
	if n := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'failed'`, string(KindReminderResync)); n != 0 {
		t.Fatalf("%d failed resync jobs, want none: a failing request is counted by itself", n)
	}
}

func TestAFailingRequestHasOneTryPerIntervalHoweverMuchOtherWorkKeepsTheJobRunning(t *testing.T) {
	oldRun := resyncRunBatches
	resyncRunBatches = 2
	t.Cleanup(func() { resyncRunBatches = oldRun })
	r := dueRemindDefinition()
	f := newRemindFX(t, r)
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.restrict()
	f.resync()
	f.wantNoJob(f.alice, id, "due")
	var definition string
	if err := f.e.db.QueryRow(`SELECT definition FROM apps WHERE id = ?`, f.app.ID).Scan(&definition); err != nil {
		t.Fatal(err)
	}

	f.regain()
	f.sql(`UPDATE apps SET definition = '{"components":"unreadable"}' WHERE id = ?`, f.app.ID)
	for range 8 {
		app := f.createFrom(f.alice, f.shared, remindDefinition(r))
		f.sql(`INSERT INTO app_rows (app_id, data, created_by, updated_by)
			VALUES (?, '{"title":"one","due":"2030-01-05"}', ?, ?)`, app.ID, f.mallory.id, f.mallory.id)
	}
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.mallory.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)

	f.resync()
	if n := f.count(`SELECT coalesce(max(failures), 5) FROM app_reminder_resyncs`); n != 1 {
		t.Fatalf("the failing request was tried %d times in one poll with the same clock, want 1", n)
	}
	if n := f.pendingResyncs(); n != 1 {
		t.Fatalf("%d requests left after the walk of the others, want the failing one only", n)
	}

	f.sql(`UPDATE apps SET definition = ? WHERE id = ?`, definition, f.app.ID)
	f.run(f.clock.now().Add(resyncRetryAfter))
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
	if f.pendingResyncs() != 0 {
		t.Fatalf("%d requests left after the repaired retry, want none", f.pendingResyncs())
	}
}

func TestARequestThatFailsIsKeptUntilItsTriesAreUsedAndThenSetAside(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	f.restrict()
	f.sql(`UPDATE apps SET definition = '{"components":"unreadable"}' WHERE id = ?`, f.app.ID)
	for range resyncTries - 1 {
		f.run(f.clock.now().Add(time.Minute))
		if f.pendingResyncs() != 1 {
			t.Fatalf("%d requests before its tries were used, want it kept", f.pendingResyncs())
		}
	}
	f.run(f.clock.now().Add(time.Minute))
	if f.pendingResyncs() != 0 || f.resyncJobs() != 0 {
		t.Fatalf("%d requests and %d jobs after the tries, want it set aside and the job done", f.pendingResyncs(), f.resyncJobs())
	}
}

func TestAnEnableOfAPersonInTwoWorkspacesPlacesTheirRemindersInEach(t *testing.T) {
	r := dueRemindDefinition()
	f := newRemindFX(t, r)
	f.sql(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'member')`, f.other, f.owner.id, f.other, f.alice.id)
	f.e.addMember(f.stranger, f.otherShared, f.alice, access.RoleEditor)
	theirs := f.createFrom(f.stranger, f.otherShared, remindDefinition(r))
	f.bulk(f.alice, 1, "2030-01-05")
	f.sql(`INSERT INTO app_rows (app_id, data, created_by, updated_by)
		VALUES (?, '{"title":"second","due":"2030-01-05"}', ?, ?)`, theirs.ID, f.alice.id, f.alice.id)
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	if n := f.pendingResyncs(); n != 2 {
		t.Fatalf("%d requests after one enable, want one per workspace", n)
	}

	f.resync()
	if n := f.pendingResyncs(); n != 0 {
		t.Fatalf("%d requests left, want none", n)
	}
	for _, ws := range []int64{f.ws, f.other} {
		got := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ? AND workspace_id = ?`,
			string(KindRecordReminder), f.alice.id, ws)
		if got != 1 {
			t.Errorf("workspace %d has %d reminders, want 1", ws, got)
		}
	}
}

func TestAResyncGoesOnAfterTheMembershipOfTheAccountThatOwnsItsJobIsRemoved(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	expect(t, f.owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/members/%d", f.ws, f.alice.id), map[string]string{"role": "admin"}), http.StatusNoContent)
	f.restrict()
	f.bulk(f.mallory, 3, "2030-01-05")
	f.regain()
	if owner := f.resyncJobOwner(); owner != f.owner.id {
		t.Fatalf("the job is owned by %d, want the lowest account %d", owner, f.owner.id)
	}

	expect(t, f.alice.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", f.ws, f.owner.id), nil), http.StatusNoContent)
	if f.resyncJobs() != 1 {
		t.Fatalf("%d resync jobs after its owner left the workspace, want it kept", f.resyncJobs())
	}
	f.resync()
	if n := f.reminderJobs(f.mallory); n != 3 || f.pendingResyncs() != 0 {
		t.Fatalf("%d reminders and %d requests after the job's owner left, want 3 and none", n, f.pendingResyncs())
	}
}
