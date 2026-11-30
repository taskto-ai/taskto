package apps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

func dueRemindDefinition() Reminder {
	return Reminder{Name: "due", Date: "due", Title: "{{title}}"}
}

func (f *remindFX) bulk(u *user, n int, due string) {
	f.e.t.Helper()
	f.sql(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO app_rows (app_id, data, created_by, updated_by)
		SELECT ?, json_object('title', 'r' || i, 'due', ?), ?, ? FROM n`, n, f.app.ID, due, u.id, u.id)
}

func (f *remindFX) count(query string, args ...any) int {
	f.e.t.Helper()
	var n int
	if err := f.e.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.e.t.Fatal(err)
	}
	return n
}

func (f *remindFX) reminderJobs(u *user) int {
	f.e.t.Helper()
	return f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ? AND dedupe_key LIKE ?`,
		string(KindRecordReminder), u.id, fmt.Sprintf("app:%d:row:%%", f.app.ID))
}

func (f *remindFX) pendingResyncs() int {
	f.e.t.Helper()
	return f.count(`SELECT count(*) FROM app_reminder_resyncs`)
}

func (f *remindFX) resyncJobs() int {
	f.e.t.Helper()
	return f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'`, string(KindReminderResync))
}

func (f *remindFX) restart() *Service {
	f.e.t.Helper()
	s := New(f.e.db, f.e.s.access)
	sch := schedule.New(f.e.db, f.e.s.access, schedule.Options{Clock: f.clock.now})
	if err := s.EnableReminders(sch); err != nil {
		f.e.t.Fatal(err)
	}
	f.sch = sch
	return s
}

func (f *remindFX) restrict() {
	f.e.t.Helper()
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder), grant(f.mallory.id, access.AppDataManager))
}

func (f *remindFX) regain() {
	f.e.t.Helper()
	full := []access.AppRole{access.AppBuilder, access.AppPublisher, access.AppDataManager}
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, full...), grant(f.mallory.id, access.AppDataManager))
}

func grantStatements(t *testing.T, rows int) int {
	t.Helper()
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.bulk(f.alice, rows, "2030-01-05")
	n := 0
	f.e.dbHooks.Observe(func(string) { n++ })
	f.restrict()
	f.e.dbHooks.Observe(nil)
	return n
}

func TestAGrantChangeRunsTheSameStatementsWhateverTheAppsRowCount(t *testing.T) {
	few, many := grantStatements(t, 5), grantStatements(t, 500)
	if few != many {
		t.Fatalf("a grant change ran %d statements for 5 rows and %d for 500: its work grows with the app", few, many)
	}
}

func TestAGrantChangePlacesNoReminderUntilTheJobRunsAndThenPlacesEachOnce(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 450, "2030-01-05")
	f.regain()
	if n := f.reminderJobs(f.alice); n != 0 {
		t.Fatalf("%d reminders placed inside the grant change, want 0", n)
	}
	if f.pendingResyncs() != 1 || f.resyncJobs() != 1 {
		t.Fatalf("%d requests and %d jobs after a grant change, want 1 and 1", f.pendingResyncs(), f.resyncJobs())
	}

	f.resync()
	if n := f.reminderJobs(f.alice); n != 450 {
		t.Fatalf("%d reminders after the job, want 450", n)
	}
	if f.pendingResyncs() != 0 {
		t.Fatalf("%d requests left after the job finished", f.pendingResyncs())
	}
	f.regain()
	f.resync()
	if n := f.reminderJobs(f.alice); n != 450 {
		t.Fatalf("%d reminders after a second grant change, want 450 again", n)
	}
}

func TestAGrantChangeSurvivesARestartBeforeTheJobRan(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))

	f.restrict()
	f.restart().sched.RunDue(context.Background())
	f.wantNoJob(f.alice, id, "due")

	f.regain()
	f.restart().sched.RunDue(context.Background())
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 5, 9, 0))
	if f.pendingResyncs() != 0 || f.resyncJobs() != 0 {
		t.Fatalf("%d requests and %d jobs left after the work", f.pendingResyncs(), f.resyncJobs())
	}
}

func TestARestartBetweenTwoBatchesResumesWhereTheLastOneStopped(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 450, "2030-01-05")
	f.regain()

	err := f.e.s.write(context.Background(), func(tx *sql.Tx) error {
		_, err := f.e.s.resyncBatch(context.Background(), tx, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.reminderJobs(f.alice); n != resyncBatchRows {
		t.Fatalf("%d reminders after one batch, want %d", n, resyncBatchRows)
	}
	var after int64
	if err := f.e.db.QueryRow(`SELECT row_after FROM app_reminder_resyncs`).Scan(&after); err != nil || after == 0 {
		t.Fatalf("cursor = %d (%v), want it after the first batch", after, err)
	}

	f.restart().sched.RunDue(context.Background())
	if n := f.reminderJobs(f.alice); n != 450 {
		t.Fatalf("%d reminders after the restart, want 450", n)
	}
	if f.pendingResyncs() != 0 {
		t.Fatal("the request outlived its work")
	}
}

func TestAGrantChangeDuringARunStartsTheWalkAgain(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 450, "2030-01-05")
	f.regain()
	err := f.e.s.write(context.Background(), func(tx *sql.Tx) error {
		_, err := f.e.s.resyncBatch(context.Background(), tx, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	f.restrict()
	var after int64
	if err := f.e.db.QueryRow(`SELECT row_after FROM app_reminder_resyncs`).Scan(&after); err != nil || after != 0 {
		t.Fatalf("cursor = %d (%v) after a second change, want it back at the start", after, err)
	}
	f.resync()
	if n := f.reminderJobs(f.alice); n != 0 {
		t.Fatalf("%d reminders for a creator who lost the app's data, want 0", n)
	}
}

func TestAGrantChangeThatFailsAfterTheRequestWasWrittenLeavesNeitherTheRequestNorTheJobNorTheGrants(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	f.e.s.access.OnAppGrantsChanged(func(context.Context, *sql.Tx, int64, int64) error { return errors.New("a later hook failed") })
	before := f.count(`SELECT count(*) FROM app_roles WHERE app_id = ? AND user_id = ?`, f.app.ID, f.alice.id)

	rec := f.setRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder), grant(f.mallory.id, access.AppDataManager))
	if rec.Code == http.StatusOK {
		t.Fatal("the change was accepted though a hook failed")
	}
	if f.pendingResyncs() != 0 || f.resyncJobs() != 0 {
		t.Fatalf("%d requests and %d jobs after a rolled back change, want none", f.pendingResyncs(), f.resyncJobs())
	}
	if after := f.count(`SELECT count(*) FROM app_roles WHERE app_id = ? AND user_id = ?`, f.app.ID, f.alice.id); after != before {
		t.Fatalf("alice has %d roles after a rolled back change, had %d", after, before)
	}
}

func TestACreatorWhoLostTheAppBetweenTheCommitAndTheJobGetsNoReminder(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 3, "2030-01-05")
	f.regain()
	f.restrict()
	f.resync()
	if n := f.reminderJobs(f.alice); n != 0 {
		t.Fatalf("%d reminders for a creator who may not read records, want 0", n)
	}
}

func TestAnEnableSurvivesARestartBeforeTheJobRan(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.resync()
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	f.wantNoJob(f.alice, id, "due")

	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.wantNoJob(f.alice, id, "due")
	if f.pendingResyncs() != 1 || f.resyncJobs() != 1 {
		t.Fatalf("%d requests and %d jobs after an enable, want 1 and 1", f.pendingResyncs(), f.resyncJobs())
	}
	f.restart().sched.RunDue(context.Background())
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 8, 9, 0))
	if f.pendingResyncs() != 0 {
		t.Fatal("the request outlived its work")
	}
}

func TestAnEnableRunsTheSameStatementsWhateverTheRowCount(t *testing.T) {
	statements := func(rows int) int {
		f := newRemindFX(t, dueRemindDefinition())
		f.regain()
		f.bulk(f.alice, rows, "2030-01-05")
		member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
		expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
		n := 0
		f.e.dbHooks.Observe(func(string) { n++ })
		expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
		f.e.dbHooks.Observe(nil)
		return n
	}
	if few, many := statements(5), statements(500); few != many {
		t.Fatalf("an enable ran %d statements for 5 rows and %d for 500", few, many)
	}
}

func TestAnEnableRestoresEveryAppOfThePersonInBatches(t *testing.T) {
	old := resyncBatchRows
	resyncBatchRows = 2
	t.Cleanup(func() { resyncBatchRows = old })
	f := newRemindFX(t, dueRemindDefinition())
	f.regain()
	f.bulk(f.alice, 5, "2030-01-05")
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.resync()
	if n := f.reminderJobs(f.alice); n != 5 {
		t.Fatalf("%d reminders after the enable, want 5", n)
	}
	f.resync()
	if n := f.reminderJobs(f.alice); n != 5 {
		t.Fatalf("%d reminders after a second run, want 5 (no duplicates)", n)
	}
	if f.reminderJobs(f.mallory) != 0 {
		t.Fatal("a reminder was placed for someone who made none of the rows")
	}
}

func TestARunThatReachesItsBatchLimitQueuesItselfAgainUntilTheWorkIsDone(t *testing.T) {
	oldRows, oldRun := resyncBatchRows, resyncRunBatches
	resyncBatchRows, resyncRunBatches = 2, 1
	t.Cleanup(func() { resyncBatchRows, resyncRunBatches = oldRows, oldRun })
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 5, "2030-01-05")
	f.regain()

	f.resync()
	if n := f.reminderJobs(f.alice); n != 5 {
		t.Fatalf("%d reminders after the run, want 5: a run that stops at its batch limit must queue itself again", n)
	}
	if f.pendingResyncs() != 0 || f.resyncJobs() != 0 {
		t.Fatalf("%d requests and %d jobs left after the work", f.pendingResyncs(), f.resyncJobs())
	}
}

func TestAnAppThatCannotBeReadDoesNotStopTheResyncOfTheOthers(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	broken := f.create(f.alice, f.shared, "Broken")
	f.restrict()
	f.bulk(f.alice, 3, "2030-01-05")
	f.regain()
	if _, err := f.e.db.Exec(`UPDATE apps SET definition = '{"components":"no"}' WHERE id = ?`, broken.ID); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE app_reminder_resyncs SET id = id + 1000 WHERE app_id = ?`, f.app.ID)
	f.sql(`INSERT INTO app_reminder_resyncs (id, workspace_id, app_id, requested_ms) VALUES (1, ?, ?, ?)`, f.ws, broken.ID, f.clock.now().UnixMilli())

	f.resync()
	if n := f.reminderJobs(f.alice); n != 3 {
		t.Fatalf("%d reminders, want the readable app's 3 placed past the broken one", n)
	}
	if n := f.count(`SELECT count(*) FROM app_reminder_resyncs WHERE app_id = ?`, broken.ID); n != 1 {
		t.Fatalf("the broken app's request was dropped (%d left), want it kept for a retry", n)
	}
}

func TestARemovedAppTakesItsRequestWithIt(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	if f.pendingResyncs() != 1 {
		t.Fatalf("%d requests, want 1", f.pendingResyncs())
	}
	f.sql(`DELETE FROM apps WHERE id = ?`, f.app.ID)
	if f.pendingResyncs() != 0 {
		t.Fatal("the request outlived its app")
	}
	f.resync()
}

func TestTheOneJobWorksOffTheRequestsOfEveryWorkspaceEachWithinItsOwn(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	theirs := f.create(f.stranger, f.otherShared, "Theirs")
	f.sql(`INSERT INTO app_reminder_resyncs (workspace_id, app_id, requested_ms) VALUES (?, ?, ?)`, f.other, theirs.ID, f.clock.now().UnixMilli())
	f.restrict()
	f.bulk(f.alice, 2, "2030-01-05")
	f.resync()
	if n := f.count(`SELECT count(*) FROM app_reminder_resyncs`); n != 0 {
		t.Fatalf("%d requests left, want the one job to have done both workspaces' work", n)
	}
	if n := f.reminderJobs(f.alice); n != 0 {
		t.Fatalf("%d reminders for a creator who may not read the app's records, want 0", n)
	}
}

func TestManyGrantChangesInARowShareOneJobAndNoneIsRefusedForWantOfRoom(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	apps := []App{f.app}
	for i := range schedule.MaxServerPerUser + 4 {
		rec := f.alice.do(http.MethodPost, appsPath(f.shared, ""), map[string]any{"name": fmt.Sprintf("Dues %d", i), "definition": remindDefinition(dueRemindDefinition())})
		expect(t, rec, http.StatusCreated)
		apps = append(apps, f.publish(f.alice, f.shared, decode[App](t, rec)))
	}
	for _, a := range apps {
		f.mustSetRoles(f.alice, f.shared, a, grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager))
	}
	if n := f.resyncJobs(); n != 1 {
		t.Fatalf("%d resync jobs for %d grant changes, want one for the workspace", n, len(apps))
	}
	if n := f.pendingResyncs(); n != len(apps) {
		t.Fatalf("%d requests, want one per app (%d)", n, len(apps))
	}
	f.resync()
	if f.pendingResyncs() != 0 {
		t.Fatalf("%d requests left after the job", f.pendingResyncs())
	}
}

func (f *remindFX) secondApp() App {
	f.e.t.Helper()
	rec := f.alice.do(http.MethodPost, appsPath(f.shared, ""), map[string]any{"name": "More dues", "definition": remindDefinition(dueRemindDefinition())})
	expect(f.e.t, rec, http.StatusCreated)
	return f.publish(f.alice, f.shared, decode[App](f.e.t, rec))
}

func TestAPersonsWalkThatMovesToAnotherAppStartsItsRowsAtTheBeginning(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	second := f.secondApp()
	f.sql(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4)
		INSERT INTO app_rows (app_id, data, created_by, updated_by)
		SELECT ?, json_object('title', 'r' || i, 'due', '2030-01-05'), ?, ? FROM n`, second.ID, f.alice.id, f.alice.id)
	f.sql(`INSERT INTO app_reminder_resyncs (workspace_id, user_id, app_after, row_after, requested_ms) VALUES (?, ?, ?, 1000000, ?)`,
		f.ws, f.alice.id, f.app.ID, f.clock.now().UnixMilli())
	err := f.e.s.write(context.Background(), func(tx *sql.Tx) error {
		return f.e.s.queueReminderResync(context.Background(), tx, f.ws)
	})
	if err != nil {
		t.Fatal(err)
	}

	f.resync()
	got := f.count(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ? AND dedupe_key LIKE ?`,
		string(KindRecordReminder), f.alice.id, fmt.Sprintf("app:%d:row:%%", second.ID))
	if got != 4 {
		t.Fatalf("%d reminders of the second app, want its 4: the row cursor of the first app was carried over", got)
	}
}

func TestAResyncGoesOnAfterThePersonWhoAskedForItLeftTheWorkspace(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.mallory, 3, "2030-01-05")
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager), grant(f.mallory.id, access.AppDataManager))
	expect(t, f.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", f.ws, f.alice.id), nil), http.StatusNoContent)
	if f.resyncJobs() != 1 {
		t.Fatalf("%d resync jobs after the person who queued it left, want it kept", f.resyncJobs())
	}

	f.resync()
	if n := f.reminderJobs(f.mallory); n != 3 {
		t.Fatalf("%d reminders after the job, want 3", n)
	}
	if f.pendingResyncs() != 0 {
		t.Fatal("the request outlived its work")
	}
}

func TestARequestWithNoJobGetsOneWhenTheServerStarts(t *testing.T) {
	f := newRemindFX(t, dueRemindDefinition())
	f.restrict()
	f.bulk(f.alice, 3, "2030-01-05")
	f.regain()
	f.sql(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindReminderResync))
	if f.resyncJobs() != 0 || f.pendingResyncs() != 1 {
		t.Fatalf("%d jobs and %d requests, want a request alone", f.resyncJobs(), f.pendingResyncs())
	}

	s := f.restart()
	if err := s.ReconcileReminderResyncs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileReminderResyncs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.resyncJobs() != 1 {
		t.Fatalf("%d jobs after starting twice, want exactly one", f.resyncJobs())
	}
	f.resync()
	if n := f.reminderJobs(f.alice); n != 3 || f.pendingResyncs() != 0 {
		t.Fatalf("%d reminders and %d requests left, want 3 and none", n, f.pendingResyncs())
	}
}
