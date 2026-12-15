package apps

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

func (s *sched) schedulesOf(u *user, a App, sp access.Space) *httptest.ResponseRecorder {
	s.e.t.Helper()
	return u.do(http.MethodGet, appPath(sp, a.ID, "/schedules"), nil)
}

func (s *sched) shown(u *user, a App) AppSchedule {
	s.e.t.Helper()
	rec := s.schedulesOf(u, a, s.shared)
	expect(s.e.t, rec, http.StatusOK)
	list := decode[AppSchedules](s.e.t, rec)
	if len(list.Schedules) != 1 || list.Schedules[0].Name != lunch {
		s.e.t.Fatalf("schedules = %+v, want only %s", list.Schedules, lunch)
	}
	return list.Schedules[0]
}

func (s *sched) pause(u *user, a App, verb string) *httptest.ResponseRecorder {
	s.e.t.Helper()
	return u.do(http.MethodPost, appPath(s.shared, a.ID, "/schedules/"+lunch+"/"+verb), map[string]any{})
}

func (s *sched) paused(a App) bool {
	s.e.t.Helper()
	var paused bool
	s.one(&paused, `SELECT paused_at IS NOT NULL FROM app_schedules WHERE app_id = ? AND name = ?`, a.ID, lunch)
	return paused
}

func (s *sched) editor(name string) *user {
	s.e.t.Helper()
	u := s.e.join(s.owner, s.ws, name)
	s.e.addMember(s.owner, s.shared, u, access.RoleEditor)
	return u
}

func TestTheListShowsWhenTheScheduleRunsNextAndAsWhom(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	got := s.shown(s.alice, a)
	if got.Action != "add_expense" || got.Calendar.At != "09:00" || got.Calendar.Zone != "Europe/Lisbon" {
		t.Fatalf("schedule = %+v", got)
	}
	if got.NextRunAt == nil || *got.NextRunAt != monday.Format(timeFormat) {
		t.Fatalf("next run = %v, want %s", got.NextRunAt, monday.Format(timeFormat))
	}
	if got.Runner == nil || got.Runner.Name != "Alice" || got.PausedAt != nil || got.LastError != "" {
		t.Fatalf("schedule = %+v, want Alice's, running", got)
	}
}

func TestTheListShowsWhenTheLastRunFailed(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.exec(`UPDATE app_schedules SET last_error = 'full', last_run_at = '2026-12-04T09:00:00.000Z' WHERE app_id = ?`, a.ID)
	got := s.shown(s.alice, a)
	if got.LastError != "full" || got.LastRunAt == nil || *got.LastRunAt != "2026-12-04T09:00:00.000Z" {
		t.Fatalf("schedule = %+v", got)
	}
}

func TestAViewerSeesTheScheduleButNeitherItsValuesNorItsRunner(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	rec := s.schedulesOf(s.bob, a, s.shared)
	expect(t, rec, http.StatusOK)
	for _, leaked := range []string{"Alice", "Lunch", "runner", "values"} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("a viewer's list holds %q: %s", leaked, rec.Body.String())
		}
	}
	if got := decode[AppSchedules](t, rec).Schedules[0]; got.NextRunAt == nil || got.Calendar.At != "09:00" {
		t.Fatalf("schedule = %+v", got)
	}
}

func TestAPersonWhoCannotReadTheAppIsToldNothingOfItsSchedules(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	hidden := s.editor("Hidden")
	s.grantIn(a, s.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	for name, u := range map[string]*user{"a member of the workspace outside the space": s.stranger, "a member of the space with no role in the app": hidden} {
		t.Run(name, func(t *testing.T) {
			expect(t, s.schedulesOf(u, a, s.shared), http.StatusNotFound)
			for _, verb := range []string{"pause", "resume"} {
				expect(t, s.pause(u, a, verb), http.StatusNotFound)
			}
		})
	}
	if s.paused(a) {
		t.Fatal("a person who can't read the app paused its schedule")
	}
}

func TestOnlyAPublisherPausesOrResumes(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.grantIn(a, s.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	submitter := s.editor("Submitter")
	s.grantIn(a, submitter.id, string(access.AppUser))
	s.grantIn(a, s.bob.id, string(access.AppReader))
	for name, u := range map[string]*user{"a viewer of the space": s.bob, "an editor who may only submit": submitter} {
		t.Run(name, func(t *testing.T) {
			rec := s.pause(u, a, "pause")
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body %s", rec.Code, rec.Body.String())
			}
			if s.paused(a) || s.mustJob(a, s.alice.id).State != schedule.StatePending {
				t.Fatal("a person who may not publish paused the schedule")
			}
		})
	}
	expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
	for name, u := range map[string]*user{"a viewer of the space": s.bob, "an editor who may only submit": submitter} {
		if rec := s.pause(u, a, "resume"); rec.Code != http.StatusForbidden {
			t.Fatalf("%s resumed: status %d; body %s", name, rec.Code, rec.Body.String())
		}
	}
	if !s.paused(a) {
		t.Fatal("a person who may not publish resumed the schedule")
	}
}

func TestAPublisherWhoCannotSubmitMayPauseButNotResume(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.grantIn(a, s.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	approver := s.editor("Approver")
	s.grantIn(a, approver.id, string(access.AppPublisher))
	expect(t, s.pause(approver, a, "pause"), http.StatusOK)
	if rec := s.pause(approver, a, "resume"); rec.Code != http.StatusForbidden || errorCode(t, rec) != "app_forbidden" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	s.noJob(a, approver.id)
	if !s.paused(a) {
		t.Fatal("a person who can't submit resumed the schedule: its runs would all fail")
	}
}

func TestAnAccessTokenCannotPauseOrResume(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	created := s.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.ws), map[string]any{"name": "laptop"})
	expect(t, created, http.StatusCreated)
	bearer := map[string]string{"Authorization": "Bearer " + decode[struct{ Token string }](t, created).Token}
	for _, verb := range []string{"pause", "resume"} {
		rec := s.alice.doWith(bearer, http.MethodPost, appPath(s.shared, a.ID, "/schedules/"+lunch+"/"+verb), map[string]any{})
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "token_refused" {
			t.Fatalf("%s with a token: status %d, body %s", verb, rec.Code, rec.Body.String())
		}
	}
	if rec := s.alice.doWith(bearer, http.MethodGet, appPath(s.shared, a.ID, "/schedules"), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("listing with a token: status %d", rec.Code)
	}
	if s.paused(a) {
		t.Fatal("a token paused the schedule")
	}
}

func TestPausingCancelsTheJobAndTheListSaysSo(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	rec := s.pause(s.alice, a, "pause")
	expect(t, rec, http.StatusOK)
	if got := decode[AppSchedule](t, rec); got.PausedAt == nil || got.NextRunAt != nil {
		t.Fatalf("reply = %+v, want paused with no next run", got)
	}
	s.noJob(a, s.alice.id)
	if got := s.shown(s.alice, a); got.PausedAt == nil || got.NextRunAt != nil {
		t.Fatalf("list = %+v", got)
	}
	s.at(monday.Add(time.Minute))
	s.runDue()
	if s.lunches(a) != 0 {
		t.Fatal("a paused schedule ran")
	}
}

func TestResumingPlansTheJobAsTheCallerAndClearsTheLastError(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
	s.exec(`UPDATE app_schedules SET last_error = 'access' WHERE app_id = ?`, a.ID)
	rec := s.pause(s.owner, a, "resume")
	expect(t, rec, http.StatusOK)
	got := decode[AppSchedule](t, rec)
	if got.PausedAt != nil || got.LastError != "" || got.NextRunAt == nil || *got.NextRunAt != monday.Format(timeFormat) {
		t.Fatalf("reply = %+v", got)
	}
	s.noJob(a, s.alice.id)
	if job := s.mustJob(a, s.owner.id); !job.RunAt.Equal(monday) {
		t.Fatalf("job = %+v", job)
	}
	s.at(monday.Add(time.Minute))
	s.runDue()
	var by int64
	s.one(&by, `SELECT created_by FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') ORDER BY id DESC LIMIT 1`, a.ID)
	if by != s.owner.id || s.lunches(a) != 1 {
		t.Fatalf("created by %d with %d lunches, want one by the person who resumed %d", by, s.lunches(a), s.owner.id)
	}
}

func TestPausingAndResumingTwiceLeavesOneStateAndOneJob(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	for range 2 {
		expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
	}
	s.noJob(a, s.alice.id)
	for range 2 {
		expect(t, s.pause(s.alice, a, "resume"), http.StatusOK)
	}
	var jobs int
	s.one(&jobs, `SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND dedupe_key = ?`, string(KindScheduledAction), scheduleKey(a.ID, lunch))
	if jobs != 1 || s.paused(a) {
		t.Fatalf("%d jobs, paused %v", jobs, s.paused(a))
	}
}

func TestResumingARunningScheduleLeavesItsRunnerAndJobAlone(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	before := s.mustJob(a, s.alice.id)
	expect(t, s.pause(s.owner, a, "resume"), http.StatusOK)
	s.noJob(a, s.owner.id)
	if after := s.mustJob(a, s.alice.id); after.ID != before.ID || after.Revision != before.Revision {
		t.Fatalf("job was replaced: %+v then %+v", before, after)
	}
	if got := s.shown(s.owner, a); got.Runner == nil || got.Runner.Name != "Alice" {
		t.Fatalf("schedule = %+v, want it still Alice's", got)
	}
}

func TestPausingAgainKeepsTheTimeOfTheFirstPause(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
	s.exec(`UPDATE app_schedules SET paused_at = '2026-12-04T10:00:00.000Z' WHERE app_id = ?`, a.ID)
	rec := s.pause(s.owner, a, "pause")
	expect(t, rec, http.StatusOK)
	if got := decode[AppSchedule](t, rec); got.PausedAt == nil || *got.PausedAt != "2026-12-04T10:00:00.000Z" {
		t.Fatalf("reply = %+v, want the first pause's time", got)
	}
}

func TestAPausedScheduleStaysPausedWhateverReplansTheApp(t *testing.T) {
	changes := map[string]func(s *sched, a App){
		"a publish that keeps the schedule": func(s *sched, a App) {
			d := s.definition()
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString})
			expect(t, s.owner.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "definition": d}), http.StatusOK)
			s.publish(s.owner, s.shared, s.current(s.owner, s.shared, a))
		},
		"a rollback": func(s *sched, a App) {
			d := s.definition()
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString})
			expect(t, s.owner.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "definition": d}), http.StatusOK)
			s.publish(s.owner, s.shared, s.current(s.owner, s.shared, a))
			expect(t, s.owner.do(http.MethodPost, appPath(s.shared, a.ID, "/rollback"), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "release": 1}), http.StatusOK)
		},
		"archiving and restoring": func(s *sched, a App) {
			s.patchArchived(s.alice, a, s.shared, true)
			s.patchArchived(s.alice, a, s.shared, false)
		},
		"moving the app": func(s *sched, a App) {
			ops := s.e.createShared(s.owner, s.ws, "Ops")
			s.e.addMember(s.owner, ops, s.alice, access.RoleEditor)
			expect(t, s.alice.do(http.MethodPost, appPath(s.shared, a.ID, "/move"), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "space_id": ops.ID}), http.StatusOK)
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			a := s.create(s.alice, s.shared, s.definition())
			expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
			change(s, a)
			s.noJob(a, s.alice.id)
			s.noJob(a, s.owner.id)
			if !s.paused(a) {
				t.Fatal("the change resumed the schedule")
			}
		})
	}
}

func TestARunClaimedBeforeThePauseInsertsNothing(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.claimAt(monday.Add(time.Minute), func(schedule.Job) {
		expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
	})
	s.handledOnce(nil)
	if s.lunches(a) != 0 {
		t.Fatalf("a claim that was paused inserted %d records", s.lunches(a))
	}
	s.noJob(a, s.alice.id)
}

func TestReviewScheduleListRechecksAccessBeforeReturning(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.grantIn(a, s.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	viewer := s.editor("Viewer")
	s.grantIn(a, viewer.id, string(access.AppReader))
	s.e.dbHooks.BeforeQuery("WHERE a.id = ? AND a.space_id = ?", func() {
		s.exec(`DELETE FROM app_roles WHERE app_id = ? AND user_id = ?`, a.ID, viewer.id)
	})
	rec := s.schedulesOf(viewer, a, s.shared)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 after access was revoked before the schedule was read; body %s", rec.Code, rec.Body.String())
	}
}

func TestAnUnpublishedAppsScheduleListRechecksAccessBeforeReturning(t *testing.T) {
	s := newSched(t)
	rec := s.alice.do(http.MethodPost, appsPath(s.shared, ""), map[string]any{"name": "Draft", "definition": s.definition()})
	expect(t, rec, http.StatusCreated)
	a := decode[App](t, rec)
	s.grantIn(a, s.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	viewer := s.editor("Viewer")
	s.grantIn(a, viewer.id, string(access.AppReader))
	if rec := s.schedulesOf(viewer, a, s.shared); rec.Code != http.StatusOK {
		t.Fatalf("a reader of the unpublished app: status %d, body %s", rec.Code, rec.Body.String())
	}
	s.e.dbHooks.BeforeQuery("WHERE a.id = ? AND a.space_id = ?", func() {
		s.exec(`DELETE FROM app_roles WHERE app_id = ? AND user_id = ?`, a.ID, viewer.id)
	})
	rec = s.schedulesOf(viewer, a, s.shared)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 after access was revoked before the unpublished app was read; body %s", rec.Code, rec.Body.String())
	}
}

func TestAScheduleTheLiveReleaseDoesNotDeclareIsNotFound(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	wrote := false
	s.e.dbHooks.BeforeQuery("UPDATE app_schedules SET paused_at", func() { wrote = true })
	missing := appPath(s.shared, a.ID, "/schedules/nope/pause")
	rec := s.alice.do(http.MethodPost, missing, map[string]any{})
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "app_schedule_not_found" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if wrote {
		t.Fatal("a pause of a schedule the app does not have wrote a row")
	}
	rec = s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": example(t)})
	expect(t, rec, http.StatusOK)
	s.publish(s.alice, s.shared, decode[App](t, rec))
	wrote = false
	s.e.dbHooks.BeforeQuery("UPDATE app_schedules SET paused_at", func() { wrote = true })
	if rec := s.pause(s.alice, a, "pause"); rec.Code != http.StatusNotFound || errorCode(t, rec) != "app_schedule_not_found" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if wrote {
		t.Fatal("a pause of a schedule the live release does not declare wrote a row")
	}
	if got := decode[AppSchedules](t, s.schedulesOf(s.alice, a, s.shared)); len(got.Schedules) != 0 {
		t.Fatalf("schedules = %+v, want none", got.Schedules)
	}
}

func TestARowTheLiveReleaseNoLongerDeclaresIsNotFoundEither(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.exec(`INSERT INTO app_schedules (app_id, name, runner_id, calendar) VALUES (?, 'ghost', ?, '{"time_zone":"UTC","at":"09:00"}')`, a.ID, s.alice.id)
	rec := s.alice.do(http.MethodPost, appPath(s.shared, a.ID, "/schedules/ghost/pause"), map[string]any{})
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "app_schedule_not_found" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	var paused bool
	s.one(&paused, `SELECT paused_at IS NOT NULL FROM app_schedules WHERE app_id = ? AND name = 'ghost'`, a.ID)
	if paused {
		t.Fatal("a refused pause was written")
	}
	if got := s.shown(s.alice, a); got.Name != lunch {
		t.Fatalf("list = %+v, want only the declared schedule", got)
	}
}

func TestResumingChecksTheRecordOfTheRunItPlans(t *testing.T) {
	for name, c := range map[string]struct {
		from   string
		status int
	}{
		"a note required from the day of the planned run":  {"2040-12-05", http.StatusBadRequest},
		"a note required from a day after the planned run": {"2040-12-06", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			s.at(future)
			a := s.create(s.alice, s.shared, s.definition())
			expect(t, s.pause(s.alice, a, "pause"), http.StatusOK)
			expect(t, s.publishDraft(s.alice, a, s.withNoteFrom(c.from)), http.StatusOK)
			s.at(futureTuesday)
			if rec := s.pause(s.alice, a, "resume"); rec.Code != c.status {
				t.Fatalf("status %d, want %d; body %s", rec.Code, c.status, rec.Body.String())
			}
			if (c.status == http.StatusOK) == s.paused(a) {
				t.Fatalf("paused = %v after a resume answered %d", s.paused(a), c.status)
			}
			if c.status == http.StatusBadRequest {
				s.noJob(a, s.alice.id)
			}
		})
	}
}

func TestAnAppFromAnotherSpaceIsNotReachedThroughThisOne(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	other := s.e.join(s.owner, s.ws, "Neighbour")
	ops := s.e.createShared(s.owner, s.ws, "Ops")
	s.e.addMember(s.owner, ops, other, access.RoleEditor)
	expect(t, other.do(http.MethodGet, appPath(ops, a.ID, "/schedules"), nil), http.StatusNotFound)
	expect(t, other.do(http.MethodPost, appPath(ops, a.ID, "/schedules/"+lunch+"/pause"), map[string]any{}), http.StatusNotFound)
	if s.paused(a) {
		t.Fatal("another space's member paused the schedule")
	}
}
