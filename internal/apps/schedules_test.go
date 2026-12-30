package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/schedule"
)

const lunch = "weekday_lunch"

var (
	friday = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	monday = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
)

type sched struct {
	*world
	clock   time.Time
	jobs    *schedule.Service
	after   func(schedule.Job)
	handled []error
}

func newSched(t *testing.T) *sched {
	t.Helper()
	s := &sched{world: newWorld(t), clock: friday}
	s.jobs = schedule.New(s.e.db, s.e.s.access, schedule.Options{Clock: func() time.Time { return s.clock }})
	err := s.jobs.Register(KindScheduledAction, func(ctx context.Context, j schedule.Job) error {
		if s.after != nil {
			s.after(j)
		}
		err := s.e.s.runScheduled(ctx, j)
		s.handled = append(s.handled, err)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s.e.s.WithScheduler(s.jobs)
	return s
}

func (s *sched) claimAt(t time.Time, after func(schedule.Job)) {
	s.at(t)
	s.after = after
	s.runDue()
	s.after = nil
}

func (s *sched) handledOnce(want error) {
	s.e.t.Helper()
	if len(s.handled) != 1 || !errors.Is(s.handled[0], want) {
		s.e.t.Fatalf("handler results = %v, want one: %v", s.handled, want)
	}
}

func (s *sched) patchArchived(u *user, a App, sp access.Space, archived bool) {
	s.e.t.Helper()
	expect(s.e.t, u.do(http.MethodPatch, appPath(sp, a.ID, ""), map[string]any{"version": s.current(u, sp, a).Version, "archived": archived}), http.StatusOK)
}

func (s *sched) definition() Definition {
	d := example(s.e.t)
	d.Collection.Fields = append(slices.Clone(d.Collection.Fields), Field{Name: "day", Type: TypeDate})
	d.Schedules = map[string]Schedule{lunch: {
		Action:      "add_expense",
		Calendar:    schedule.Calendar{Days: []string{"mon", "tue", "wed", "thu", "fri"}, At: "09:00", Zone: "Europe/Lisbon"},
		Values:      map[string]any{"description": "Lunch", "amount": float64(12)},
		TodayFields: []string{"day"},
	}}
	return d
}

func (s *sched) create(u *user, sp access.Space, def Definition) App {
	s.e.t.Helper()
	rec := u.do(http.MethodPost, appsPath(sp, ""), map[string]any{"name": "Scheduled", "definition": def})
	expect(s.e.t, rec, http.StatusCreated)
	return s.publish(u, sp, decode[App](s.e.t, rec))
}

func (s *sched) current(u *user, sp access.Space, a App) App { return s.view(u, sp, a) }

func (s *sched) job(a App, runner int64) (schedule.Job, error) {
	return s.jobs.Find(context.Background(), s.e.db, runner, KindScheduledAction, scheduleKey(a.ID, lunch))
}

func (s *sched) mustJob(a App, runner int64) schedule.Job {
	s.e.t.Helper()
	j, err := s.job(a, runner)
	if err != nil {
		s.e.t.Fatalf("no job of user %d for the app: %v", runner, err)
	}
	return j
}

func (s *sched) noJob(a App, runner int64) {
	s.e.t.Helper()
	if j, err := s.job(a, runner); !errors.Is(err, schedule.ErrNotFound) {
		s.e.t.Fatalf("a job of user %d is left: %+v, %v", runner, j, err)
	}
}

func (s *sched) records(a App) []map[string]any {
	s.e.t.Helper()
	rows, err := s.e.db.Query(`SELECT data FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') AND deleted_at IS NULL ORDER BY id`, a.ID)
	if err != nil {
		s.e.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			s.e.t.Fatal(err)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			s.e.t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

func (s *sched) lunches(a App) int {
	n := 0
	for _, r := range s.records(a) {
		if r["description"] == "Lunch" {
			n++
		}
	}
	return n
}

func (s *sched) exec(query string, args ...any) {
	s.e.t.Helper()
	if _, err := s.e.db.Exec(query, args...); err != nil {
		s.e.t.Fatal(err)
	}
}

func (s *sched) one(dest any, query string, args ...any) {
	s.e.t.Helper()
	if err := s.e.db.QueryRow(query, args...).Scan(dest); err != nil {
		s.e.t.Fatal(err)
	}
}

func (s *sched) at(t time.Time) { s.clock = t }

func (s *sched) runDue() { s.jobs.RunDue(context.Background()) }

func (s *sched) lastError(a App) string {
	s.e.t.Helper()
	var code *string
	err := s.e.db.QueryRow(`SELECT last_error FROM app_schedules WHERE app_id = ? AND name = ?`, a.ID, lunch).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) || code == nil {
		return ""
	}
	if err != nil {
		s.e.t.Fatal(err)
	}
	return *code
}

func (s *sched) notices(user int64) int {
	s.e.t.Helper()
	var n int
	s.one(&n, `SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, user, notifications.KindAppScheduleFailed)
	return n
}

func TestDefinitionChecksSchedules(t *testing.T) {
	s := newSched(t)
	cases := map[string]func(d *Definition){
		"an update action": func(d *Definition) {
			sc := d.Schedules[lunch]
			sc.Action = "remove"
			d.Actions["remove"] = Action{Kind: ActionDelete}
			d.Schedules[lunch] = sc
		},
		"an unknown action": func(d *Definition) {
			sc := d.Schedules[lunch]
			sc.Action = "nothing"
			d.Schedules[lunch] = sc
		},
		"an unknown field": func(d *Definition) { d.Schedules[lunch].Values["nowhere"] = "x" },
		"a value of the wrong type": func(d *Definition) {
			d.Schedules[lunch].Values["amount"] = "plenty"
		},
		"a today field that is not a date": func(d *Definition) {
			sc := d.Schedules[lunch]
			delete(sc.Values, "description")
			sc.TodayFields = []string{"description"}
			d.Schedules[lunch] = sc
		},
		"a field set twice": func(d *Definition) { d.Schedules[lunch].Values["day"] = "2026-01-01" },
		"a today field named twice": func(d *Definition) {
			sc := d.Schedules[lunch]
			sc.TodayFields = []string{"day", "day"}
			d.Schedules[lunch] = sc
		},
		"a record that does not fit": func(d *Definition) {
			delete(d.Schedules[lunch].Values, "description")
		},
		"a calendar with no zone": func(d *Definition) {
			sc := d.Schedules[lunch]
			sc.Calendar.Zone = ""
			d.Schedules[lunch] = sc
		},
		"a name that is not a name": func(d *Definition) { d.Schedules["Not A Name"] = d.Schedules[lunch] },
		"six schedules": func(d *Definition) {
			for i := 0; i < 5; i++ {
				d.Schedules[fmt.Sprintf("more_%d", i)] = d.Schedules[lunch]
			}
		},
		"definition version 3": func(d *Definition) { d.DefinitionVersion = 3 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := s.definition()
			mutate(&d)
			if _, err := d.Check(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Check = %v, want it refused", err)
			}
		})
	}
	for name, c := range map[string]struct {
		field Field
		value any
	}{
		"an attachment field": {Field{Name: "photo", Type: TypeAttachment}, strings.Repeat("ab", 16)},
		"a location field": {Field{Name: "photo", Type: TypeLocation},
			map[string]any{"lat": 38.7, "lon": -9.1, "source": "manual", "captured_at": "2026-01-01T00:00:00Z"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := s.definition()
			d.Collection.Fields = append(d.Collection.Fields, c.field)
			d.Schedules[lunch].Values["photo"] = c.value
			if _, err := d.Check(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Check = %v, want it refused", err)
			}
		})
	}
	t.Run("an action that only opens a screen", func(t *testing.T) {
		d := planner(t)
		d.Schedules = map[string]Schedule{lunch: {Action: "new_task",
			Calendar: schedule.Calendar{At: "09:00", Zone: "Europe/Lisbon"}}}
		if _, err := d.Check(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Check = %v, want it refused", err)
		}
	})
	t.Run("a valid one", func(t *testing.T) {
		d, err := s.definition().Check()
		if err != nil {
			t.Fatal(err)
		}
		if d.DefinitionVersion != DefinitionVersion || !slices.Contains(d.Requires, SchedulesCapability) {
			t.Fatalf("version %d, requires %v", d.DefinitionVersion, d.Requires)
		}
	})
}

func TestPublishPlansTheJobAtTheNextOccurrenceAsThePublisher(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	job := s.mustJob(a, s.alice.id)
	if !job.RunAt.Equal(monday) || job.SpaceID != s.shared.ID || job.WorkspaceID != s.ws {
		t.Fatalf("job = %+v, want %s in the app's space", job, monday)
	}
	if strings.Contains(string(job.Payload), "Lunch") || strings.Contains(string(job.Payload), "12") {
		t.Fatalf("the payload holds record values: %s", job.Payload)
	}
	var runner int64
	s.one(&runner, `SELECT runner_id FROM app_schedules WHERE app_id = ? AND name = ?`, a.ID, lunch)
	if runner != s.alice.id {
		t.Fatalf("runner = %d, want %d", runner, s.alice.id)
	}
}

func TestPublishingWithoutTheScheduleCancelsItsJob(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	plain := example(t)
	rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": plain})
	expect(t, rec, http.StatusOK)
	s.publish(s.alice, s.shared, decode[App](t, rec))
	s.noJob(a, s.alice.id)
	var n int
	s.one(&n, `SELECT count(*) FROM app_schedules WHERE app_id = ?`, a.ID)
	if n != 0 {
		t.Fatalf("%d schedule rows are left", n)
	}
}

func TestAPublishThatKeepsTheScheduleLeavesItsJobAlone(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	before := s.mustJob(a, s.alice.id)
	d := s.definition()
	d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString})
	rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": d})
	expect(t, rec, http.StatusOK)
	s.publish(s.alice, s.shared, decode[App](t, rec))
	after := s.mustJob(a, s.alice.id)
	if after.ID != before.ID || after.Revision != before.Revision {
		t.Fatalf("job was replaced: %+v then %+v", before, after)
	}
}

func TestRollbackPlansTheJobAsThePersonRollingBack(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": example(t)})
	expect(t, rec, http.StatusOK)
	a = s.publish(s.alice, s.shared, decode[App](t, rec))
	s.noJob(a, s.alice.id)
	expect(t, s.owner.do(http.MethodPost, appPath(s.shared, a.ID, "/rollback"), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "release": 1}), http.StatusOK)
	s.noJob(a, s.alice.id)
	if job := s.mustJob(a, s.owner.id); job.UserID != s.owner.id || !job.RunAt.Equal(monday) {
		t.Fatalf("job = %+v", job)
	}
}

func TestAPublishByAnotherPersonMovesTheScheduleToThem(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	d := s.definition()
	d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString})
	rec := s.owner.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "definition": d})
	expect(t, rec, http.StatusOK)
	s.publish(s.owner, s.shared, decode[App](t, rec))
	s.noJob(a, s.alice.id)
	s.mustJob(a, s.owner.id)
	s.at(monday.Add(time.Minute))
	s.runDue()
	var by int64
	s.one(&by, `SELECT created_by FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') ORDER BY id DESC LIMIT 1`, a.ID)
	if by != s.owner.id || s.lunches(a) != 1 {
		t.Fatalf("created by %d with %d lunches, want one by the new publisher %d", by, s.lunches(a), s.owner.id)
	}
}

func TestArchivingCancelsTheJobAndRestoringPlansItAgainForTheSameRunner(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	patch := func(archived bool) {
		expect(t, s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "archived": archived}), http.StatusOK)
	}
	patch(true)
	s.noJob(a, s.alice.id)
	var n int
	s.one(&n, `SELECT count(*) FROM app_schedules WHERE app_id = ?`, a.ID)
	if n != 1 {
		t.Fatalf("archiving dropped the schedule: %d rows", n)
	}
	patch(false)
	if job := s.mustJob(a, s.alice.id); !job.RunAt.Equal(monday) {
		t.Fatalf("job = %+v", job)
	}
}

func TestMovingTheAppMovesTheJobOnlyWhereTheRunnerCanRead(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	move := func(u *user, to access.Space) {
		expect(t, u.do(http.MethodPost, appPath(s.shared, a.ID, "/move"), map[string]any{"version": s.current(u, s.shared, a).Version, "space_id": to.ID}), http.StatusOK)
	}
	move(s.alice, s.alicePrivate)
	if job := s.mustJob(a, s.alice.id); job.SpaceID != s.alicePrivate.ID {
		t.Fatalf("job = %+v, want the space it moved to", job)
	}
	s.exec(`UPDATE apps SET space_id = ? WHERE id = ?`, s.shared.ID, a.ID)
	ops := s.e.createShared(s.owner, s.ws, "Ops")
	expect(t, s.owner.do(http.MethodPost, appPath(s.shared, a.ID, "/move"), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "space_id": ops.ID}), http.StatusOK)
	s.noJob(a, s.alice.id)
}

func TestADueJobInsertsOneRecordInTheCalendarsZoneAndPlansTheNext(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.at(monday.Add(time.Minute))
	s.runDue()
	got := s.records(a)
	last := got[len(got)-1]
	if s.lunches(a) != 1 || last["day"] != "2026-12-07" || last["amount"] != float64(12) {
		t.Fatalf("records = %v", got)
	}
	var by int64
	s.one(&by, `SELECT created_by FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') ORDER BY id DESC LIMIT 1`, a.ID)
	if by != s.alice.id {
		t.Fatalf("the record was made by %d, want the runner %d", by, s.alice.id)
	}
	if job := s.mustJob(a, s.alice.id); !job.RunAt.Equal(monday.Add(24 * time.Hour)) {
		t.Fatalf("next = %s", job.RunAt)
	}
	var receipts int
	s.one(&receipts, `SELECT count(*) FROM app_operations WHERE app_id = ? AND user_id = ? AND operation LIKE 'sched-%'`, a.ID, s.alice.id)
	if receipts != 1 {
		t.Fatalf("%d receipts keyed by the occurrence, want 1", receipts)
	}
	s.at(monday.Add(24*time.Hour + time.Minute))
	s.runDue()
	if s.lunches(a) != 2 {
		t.Fatalf("the next day's run inserted %d records in all, want 2", s.lunches(a))
	}
}

func TestTheDateIsTheCalendarsDayNotUTCs(t *testing.T) {
	s := newSched(t)
	d := s.definition()
	d.Schedules[lunch] = Schedule{
		Action: "add_expense", Values: d.Schedules[lunch].Values, TodayFields: []string{"day"},
		Calendar: schedule.Calendar{Days: []string{"mon"}, At: "08:00", Zone: "Pacific/Auckland"},
	}
	a := s.create(s.alice, s.shared, d)
	job := s.mustJob(a, s.alice.id)
	s.at(job.RunAt.Add(time.Minute))
	s.runDue()
	if got := s.records(a); got[len(got)-1]["day"] != "2026-12-07" {
		t.Fatalf("day = %v, a run at %s UTC is Monday in Auckland", got[len(got)-1]["day"], job.RunAt)
	}
}

func TestARecordTheCollectionCannotTakeIsNotedAndTheNextRunStillPlanned(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.e.s.WithQuota(quota.New(s.e.db, quota.Limits{Workspace: 1}, nil))
	s.at(monday.Add(time.Minute))
	s.runDue()
	if s.lunches(a) != 0 || s.lastError(a) != scheduleErrFull || s.notices(s.alice.id) != 1 {
		t.Fatalf("lunches %d, last_error %q, notices %d", s.lunches(a), s.lastError(a), s.notices(s.alice.id))
	}
	if job := s.mustJob(a, s.alice.id); !job.RunAt.Equal(monday.Add(24 * time.Hour)) {
		t.Fatalf("next = %s", job.RunAt)
	}
}

func (s *sched) dropTrigger(name string) { s.exec(`DROP TRIGGER ` + name) }

func (s *sched) onlyJob(a App) schedule.Job {
	s.e.t.Helper()
	return s.mustJob(a, s.alice.id)
}

func TestACancelledClaimInsertsNothing(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.claimAt(monday.Add(time.Minute), func(schedule.Job) {
		s.patchArchived(s.alice, a, s.shared, true)
		s.patchArchived(s.alice, a, s.shared, false)
	})
	s.handledOnce(nil)
	if s.lunches(a) != 0 {
		t.Fatalf("a claim that was cancelled inserted %d records", s.lunches(a))
	}
	if job := s.onlyJob(a); job.State != schedule.StatePending || !job.RunAt.Equal(monday.Add(24*time.Hour)) {
		t.Fatalf("job = %+v, want the restored schedule's, due the next day", job)
	}
}

func TestAnUnleasedTryWritesNoBookkeeping(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	job := s.onlyJob(a)
	p := schedulePayload{App: a.ID, Name: lunch}
	ctx := context.Background()
	if err := s.e.s.failSchedule(ctx, job, p, scheduleErrAccess); !errors.Is(err, schedule.ErrAccessLost) {
		t.Fatalf("failSchedule = %v", err)
	}
	if err := s.e.s.settleSchedule(ctx, job, p, s.definition().Schedules[lunch], scheduleErrFull); err != nil {
		t.Fatal(err)
	}
	if s.lastError(a) != "" || s.notices(s.alice.id) != 0 {
		t.Fatalf("last_error %q, notices %d", s.lastError(a), s.notices(s.alice.id))
	}
	if after := s.onlyJob(a); !after.RunAt.Equal(job.RunAt) || after.Revision != job.Revision {
		t.Fatalf("a try with no lease moved the job: %+v", after)
	}
}

func TestADisabledRunnerIsHeldAndInsertsNothing(t *testing.T) {
	for name, disableAt := range map[string]func(s *sched){
		"before the claim": func(s *sched) {
			s.exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, friday.Format(time.RFC3339), s.alice.id)
		},
		"after the scheduler authorized the claim": func(s *sched) {
			s.after = func(schedule.Job) {
				s.exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, friday.Format(time.RFC3339), s.alice.id)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			a := s.create(s.alice, s.shared, s.definition())
			disableAt(s)
			s.at(monday.Add(time.Minute))
			s.runDue()
			s.after = nil
			if s.lunches(a) != 0 {
				t.Fatal("a disabled person's schedule ran")
			}
			if job := s.onlyJob(a); job.State != schedule.StatePending {
				t.Fatalf("job = %+v, want it held for when they come back", job)
			}
			if s.lastError(a) != "" || s.notices(s.alice.id) != 0 {
				t.Fatalf("last_error %q, notices %d: nothing is lost by waiting", s.lastError(a), s.notices(s.alice.id))
			}
			s.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, s.alice.id)
			s.at(monday.Add(10 * time.Minute))
			s.runDue()
			if s.lunches(a) != 1 {
				t.Fatalf("%d records after they came back, want the held run", s.lunches(a))
			}
		})
	}
}

func TestRestoringTheAppOfADisabledRunnerKeepsItsJob(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, friday.Format(time.RFC3339), s.alice.id)
	s.patchArchived(s.owner, a, s.shared, true)
	s.patchArchived(s.owner, a, s.shared, false)
	s.onlyJob(a)
}

func TestARunAfterTheRunnerLostAccessInsertsNothing(t *testing.T) {
	cases := map[string]struct {
		lose  func(s *sched, a App)
		space func(s *sched) access.Space
		told  int
	}{
		"the space": {
			lose: func(s *sched, a App) {
				s.dropTrigger("space_members_drop_jobs")
				s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.shared.ID, s.alice.id)
			},
			space: func(s *sched) access.Space { return s.shared },
			told:  1,
		},
		"the workspace, in a private space": {
			lose: func(s *sched, a App) {
				s.dropTrigger("memberships_drop_jobs")
				s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.ws, s.alice.id)
			},
			space: func(s *sched) access.Space { return s.alicePrivate },
		},
		"the workspace, in a shared space": {
			lose: func(s *sched, a App) {
				s.dropTrigger("memberships_drop_jobs")
				s.dropTrigger("space_members_drop_jobs")
				s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.ws, s.alice.id)
			},
			space: func(s *sched) access.Space { return s.shared },
		},
		"write access to the space": {
			lose: func(s *sched, a App) {
				s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, s.shared.ID, s.alice.id)
			},
			space: func(s *sched) access.Space { return s.shared },
			told:  1,
		},
		"the right to submit to the app, with the space's write access kept": {
			lose:  func(s *sched, a App) { s.grantIn(a, s.alice.id, string(access.AppReader)) },
			space: func(s *sched) access.Space { return s.shared },
			told:  1,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			a := s.create(s.alice, c.space(s), s.definition())
			s.claimAt(monday.Add(time.Minute), func(schedule.Job) { c.lose(s, a) })
			s.handledOnce(schedule.ErrAccessLost)
			if s.lunches(a) != 0 {
				t.Fatal("a person who lost access inserted a record")
			}
			if s.notices(s.alice.id) != c.told {
				t.Fatalf("notices = %d, want %d", s.notices(s.alice.id), c.told)
			}
			if c.told == 1 {
				if job := s.onlyJob(a); job.State != schedule.StateFailed || s.lastError(a) != scheduleErrAccess {
					t.Fatalf("job = %+v, last_error %q, want it ended with access", job, s.lastError(a))
				}
			}
		})
	}
}

func TestAClaimedRunOfAStaleJobEndsNormallyWithNothingWritten(t *testing.T) {
	cases := map[string]func(s *sched, a App){
		"an archived app": func(s *sched, a App) {
			s.exec(`UPDATE apps SET archived_at = ? WHERE id = ?`, friday.Format(time.RFC3339), a.ID)
		},
		"an unpublished app": func(s *sched, a App) { s.exec(`UPDATE apps SET live_release = NULL WHERE id = ?`, a.ID) },
		"an app that moved": func(s *sched, a App) {
			s.exec(`UPDATE apps SET space_id = ? WHERE id = ?`, s.e.createShared(s.owner, s.ws, "Ops").ID, a.ID)
		},
		"a schedule that is gone": func(s *sched, a App) {
			s.dropTrigger("app_schedules_drop_job")
			s.exec(`DELETE FROM app_schedules WHERE app_id = ?`, a.ID)
		},
		"a schedule of another runner": func(s *sched, a App) {
			s.exec(`UPDATE app_schedules SET runner_id = ? WHERE app_id = ?`, s.owner.id, a.ID)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			a := s.create(s.alice, s.shared, s.definition())
			s.claimAt(monday.Add(time.Minute), func(schedule.Job) { change(s, a) })
			s.handledOnce(nil)
			if s.lunches(a) != 0 {
				t.Fatal("a stale job inserted a record")
			}
			if job, err := s.job(a, s.alice.id); err != nil || job.State != schedule.StateDone {
				t.Fatalf("job = %+v, %v, want it done: nothing is lost, planning it again is a publish or a restore", job, err)
			}
			if s.lastError(a) != "" || s.notices(s.alice.id) != 0 {
				t.Fatalf("last_error %q, notices %d", s.lastError(a), s.notices(s.alice.id))
			}
		})
	}
}

func (s *sched) receiptOf(a App, job schedule.Job) {
	s.e.t.Helper()
	ctx := context.Background()
	sch := s.definition().Schedules[lunch]
	planned, err := scheduledContext(sch, job.RunAt)
	if err != nil {
		s.e.t.Fatal(err)
	}
	actor := Actor{UserID: job.UserID}
	err = s.e.s.write(ctx, func(tx *sql.Tx) error {
		acc, err := appAccessBy(ctx, s.e.s.access.On(tx), actor, job.SpaceID, a.ID)
		if err != nil {
			return err
		}
		_, err = s.e.s.changeIn(ctx, tx, actor, job.SpaceID, a.ID, scheduledAction(sch, job, a.ID, planned, a.Live.Number), acc)
		return err
	})
	if err != nil {
		s.e.t.Fatal(err)
	}
}

func TestARepublishAfterAnOccurrenceWasInsertedStillPlansTheNext(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	job := s.onlyJob(a)
	s.at(monday.Add(time.Minute))
	s.receiptOf(a, job)
	d := s.definition()
	d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString})
	rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": d})
	expect(t, rec, http.StatusOK)
	s.publish(s.alice, s.shared, decode[App](t, rec))
	if kept := s.onlyJob(a); kept.ID != job.ID || !kept.RunAt.Equal(job.RunAt) {
		t.Fatalf("job = %+v, want the occurrence kept", kept)
	}
	s.runDue()
	if s.lunches(a) != 1 {
		t.Fatalf("%d records, want the one inserted before the republish", s.lunches(a))
	}
	if next := s.onlyJob(a); next.State != schedule.StatePending || !next.RunAt.Equal(monday.Add(24*time.Hour)) || s.lastError(a) != "" {
		t.Fatalf("job = %+v, last_error %q, want the next day planned", next, s.lastError(a))
	}
}

func TestAReceiptOfTheOccurrenceDoesNotOutliveTheRightToSubmit(t *testing.T) {
	for name, lose := range map[string]func(s *sched, a App){
		"the app's submit right, with the space's write access kept": func(s *sched, a App) { s.grantIn(a, s.alice.id, string(access.AppReader)) },
		"write access to the space": func(s *sched, a App) {
			s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, s.shared.ID, s.alice.id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			a := s.create(s.alice, s.shared, s.definition())
			s.receiptOf(a, s.onlyJob(a))
			s.claimAt(monday.Add(time.Minute), func(schedule.Job) { lose(s, a) })
			s.handledOnce(schedule.ErrAccessLost)
			if job := s.onlyJob(a); job.State != schedule.StateFailed || s.lastError(a) != scheduleErrAccess || s.notices(s.alice.id) != 1 {
				t.Fatalf("job = %+v, last_error %q, notices %d, want it ended with access and told", job, s.lastError(a), s.notices(s.alice.id))
			}
		})
	}
}

func TestAnUnrelatedReceiptWithTheOccurrencesKeyIsNotTheOccurrence(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	job := s.onlyJob(a)
	_, err := s.e.s.RunAction(context.Background(), Actor{UserID: s.alice.id}, s.shared.ID, a.ID, ActionRun{
		Action: "add_expense", Context: map[string]any{"description": "Unrelated", "amount": float64(1)},
		ExpectedRelease: a.Live.Number, Operation: scheduledOperation(job),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.claimAt(monday.Add(time.Minute), nil)
	s.handledOnce(nil)
	if s.lunches(a) != 0 {
		t.Fatalf("%d lunches: the unrelated receipt stood for the occurrence", s.lunches(a))
	}
	if s.lastError(a) != scheduleErrInvalid || s.notices(s.alice.id) != 1 {
		t.Fatalf("last_error %q, notices %d, want the occurrence noted as not run and told", s.lastError(a), s.notices(s.alice.id))
	}
	if next := s.onlyJob(a); next.State != schedule.StatePending || !next.RunAt.Equal(monday.Add(24*time.Hour)) {
		t.Fatalf("job = %+v, want the next day planned", next)
	}
}

func TestMovingTheAppOfADisabledRunnerFollowsTheirMembership(t *testing.T) {
	disable := func(s *sched) {
		s.exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, friday.Format(time.RFC3339), s.alice.id)
	}
	move := func(s *sched, a App, to access.Space) {
		expect(s.e.t, s.owner.do(http.MethodPost, appPath(s.shared, a.ID, "/move"), map[string]any{"version": s.current(s.owner, s.shared, a).Version, "space_id": to.ID}), http.StatusOK)
	}
	t.Run("into a space they are not in", func(t *testing.T) {
		s := newSched(t)
		a := s.create(s.alice, s.shared, s.definition())
		disable(s)
		move(s, a, s.e.createShared(s.owner, s.ws, "Ops"))
		s.noJob(a, s.alice.id)
	})
	t.Run("into a space they are in", func(t *testing.T) {
		s := newSched(t)
		a := s.create(s.alice, s.shared, s.definition())
		ops := s.e.createShared(s.owner, s.ws, "Ops")
		s.e.addMember(s.owner, ops, s.alice, access.RoleEditor)
		disable(s)
		move(s, a, ops)
		if job := s.onlyJob(a); job.SpaceID != ops.ID || job.State != schedule.StatePending {
			t.Fatalf("job = %+v, want it held in the space the app moved to", job)
		}
	})
}

func TestARepublishChecksTheDateOfTheMissedRunItKeeps(t *testing.T) {
	publishWith := func(s *sched, a App, before string) *httptest.ResponseRecorder {
		d := s.definition()
		d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString,
			RequiredWhen: &Rule{Field: "day", Op: "lt", Value: before}})
		rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": d})
		expect(s.e.t, rec, http.StatusOK)
		return s.alice.do(http.MethodPost, appPath(s.shared, a.ID, "/publish"), map[string]any{"version": decode[App](s.e.t, rec).Version, "acknowledge": []SchemaChange{}})
	}
	for name, c := range map[string]struct {
		before string
		status int
	}{
		"a note required before a date after the kept one":        {"2026-01-01", http.StatusBadRequest},
		"a note required before a date earlier than the kept one": {"2025-01-01", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			s.at(time.Date(2025, 11, 28, 10, 0, 0, 0, time.UTC))
			a := s.create(s.alice, s.shared, s.definition())
			kept := s.onlyJob(a)
			s.at(time.Date(2025, 12, 3, 10, 0, 0, 0, time.UTC))
			expect(t, publishWith(s, a, c.before), c.status)
			if after := s.onlyJob(a); after.ID != kept.ID || !after.RunAt.Equal(kept.RunAt) {
				t.Fatalf("job = %+v, want the missed occurrence kept", after)
			}
		})
	}
}
func TestADateRuleIsCheckedWithTheDayTheRunWillWrite(t *testing.T) {
	s := newSched(t)
	for name, c := range map[string]struct {
		op      string
		refused bool
	}{
		"a rule that asks for a note from the year 2001 on": {"gte", true},
		"a rule that asks for a note before the year 2001":  {"lt", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := s.definition()
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "note", Type: TypeString,
				RequiredWhen: &Rule{Field: "day", Op: c.op, Value: "2001-01-01"}})
			_, err := d.Check()
			if c.refused != errors.Is(err, ErrInvalid) || err != nil && !c.refused {
				t.Fatalf("Check = %v, want refused: %v", err, c.refused)
			}
		})
	}
}

func TestAnotherPersonIsNeverTheActorOfAJob(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.exec(`UPDATE app_schedules SET runner_id = ? WHERE app_id = ?`, s.owner.id, a.ID)
	s.claimAt(monday.Add(time.Minute), nil)
	if s.lunches(a) != 0 {
		t.Fatal("a job of someone who didn't publish the release inserted a record")
	}
}

func TestAScheduleWithoutARunnerIsNotPlanned(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.exec(`UPDATE app_schedules SET runner_id = NULL WHERE app_id = ?`, a.ID)
	s.exec(`DELETE FROM scheduled_jobs`)
	s.patchArchived(s.alice, a, s.shared, true)
	s.patchArchived(s.alice, a, s.shared, false)
	var n int
	s.one(&n, `SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(KindScheduledAction))
	if n != 0 {
		t.Fatalf("%d jobs planned with no runner", n)
	}
}

func TestRemovingAnAppRemovesItsJobs(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.onlyJob(a)
	s.exec(`DELETE FROM apps WHERE id = ?`, a.ID)
	s.noJob(a, s.alice.id)
}

var (
	future        = time.Date(2040, 11, 30, 10, 0, 0, 0, time.UTC)
	futureMonday  = time.Date(2040, 12, 3, 9, 0, 0, 0, time.UTC)
	futureTuesday = time.Date(2040, 12, 4, 10, 0, 0, 0, time.UTC)
)

func (s *sched) withNoteFrom(day string) Definition {
	d := s.definition()
	f := Field{Name: "note", Type: TypeString}
	if day != "" {
		f.RequiredWhen = &Rule{Field: "day", Op: "gte", Value: day}
	}
	d.Collection.Fields = append(d.Collection.Fields, f)
	return d
}

func (s *sched) publishDraft(u *user, a App, d Definition) *httptest.ResponseRecorder {
	s.e.t.Helper()
	rec := u.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(u, s.shared, a).Version, "definition": d})
	expect(s.e.t, rec, http.StatusOK)
	return u.do(http.MethodPost, appPath(s.shared, a.ID, "/publish"), map[string]any{"version": decode[App](s.e.t, rec).Version, "acknowledge": []SchemaChange{}})
}

func (s *sched) rollbackTo(u *user, a App, release int64) *httptest.ResponseRecorder {
	s.e.t.Helper()
	return u.do(http.MethodPost, appPath(s.shared, a.ID, "/rollback"), map[string]any{"version": s.current(u, s.shared, a).Version, "release": release})
}

func TestARollbackChecksTheDateOfTheRunItKeeps(t *testing.T) {
	for name, c := range map[string]struct {
		from   string
		status int
	}{
		"a note required from the day of the kept run":  {"2040-12-04", http.StatusBadRequest},
		"a note required from a day after the kept run": {"2040-12-05", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSched(t)
			s.at(future)
			a := s.create(s.alice, s.shared, s.withNoteFrom(c.from))
			expect(t, s.publishDraft(s.alice, a, s.withNoteFrom("")), http.StatusOK)
			s.at(futureMonday.Add(time.Minute))
			s.runDue()
			kept := s.onlyJob(a)
			if !kept.RunAt.Equal(futureTuesday.Add(-time.Hour)) {
				t.Fatalf("the next run is due %s, want the Tuesday", kept.RunAt)
			}
			expect(t, s.rollbackTo(s.alice, a, 1), c.status)
			after := s.onlyJob(a)
			if after.ID != kept.ID || !after.RunAt.Equal(kept.RunAt) {
				t.Fatalf("job = %+v, want the run kept", after)
			}
			if live := s.current(s.alice, s.shared, a).Live.Number; (c.status == http.StatusOK) != (live == 1) {
				t.Fatalf("live release %d after a rollback answered %d", live, c.status)
			}
		})
	}
}

func TestARollbackChecksTheDateOfTheRunItPlans(t *testing.T) {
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
			a := s.create(s.alice, s.shared, s.withNoteFrom(c.from))
			expect(t, s.publishDraft(s.alice, a, example(t)), http.StatusOK)
			s.noJob(a, s.alice.id)
			s.at(futureTuesday)
			expect(t, s.rollbackTo(s.alice, a, 1), c.status)
			if c.status == http.StatusOK {
				if job := s.onlyJob(a); !job.RunAt.Equal(futureTuesday.Add(23 * time.Hour)) {
					t.Fatalf("job = %+v, want the Wednesday", job)
				}
				return
			}
			s.noJob(a, s.alice.id)
		})
	}
}

func TestAPublishChecksTheDateOfTheRunItPlans(t *testing.T) {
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
			a := s.create(s.alice, s.shared, example(t))
			s.at(futureTuesday)
			expect(t, s.publishDraft(s.alice, a, s.withNoteFrom(c.from)), c.status)
			if c.status == http.StatusBadRequest {
				s.noJob(a, s.alice.id)
			}
		})
	}
}

func TestAPublishChecksTheKeptRunWithItsOwnDayNotTheNextCalendarDay(t *testing.T) {
	s := newSched(t)
	s.at(time.Date(2020, 11, 27, 10, 0, 0, 0, time.UTC))
	a := s.create(s.alice, s.shared, s.definition())
	kept := s.onlyJob(a)
	rec := s.alice.do(http.MethodPatch, appPath(s.shared, a.ID, ""), map[string]any{"version": s.current(s.alice, s.shared, a).Version, "definition": s.withNoteFrom("2099-01-01")})
	expect(t, rec, http.StatusOK)
	s.exec(`UPDATE apps SET definition = replace(definition, '2099-01-01', '2020-12-02') WHERE id = ?`, a.ID)
	s.at(time.Date(2020, 12, 2, 10, 0, 0, 0, time.UTC))
	expect(t, s.alice.do(http.MethodPost, appPath(s.shared, a.ID, "/publish"), map[string]any{"version": decode[App](t, rec).Version, "acknowledge": []SchemaChange{}}), http.StatusOK)
	if after := s.onlyJob(a); after.ID != kept.ID || !after.RunAt.Equal(kept.RunAt) {
		t.Fatalf("job = %+v, want the missed run kept", after)
	}
}

func TestAReceiptOfTheOccurrenceSettlesItWithoutPlanningTheRecordAgain(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	s.receiptOf(a, s.onlyJob(a))
	s.dropTrigger("app_releases_immutable")
	s.exec(`UPDATE app_releases SET definition = json_remove(definition, '$.schedules.weekday_lunch.values.description') WHERE app_id = ?`, a.ID)
	s.claimAt(monday.Add(time.Minute), nil)
	s.handledOnce(nil)
	if s.lunches(a) != 1 || s.lastError(a) != "" || s.notices(s.alice.id) != 0 {
		t.Fatalf("lunches %d, last_error %q, notices %d, want the inserted run settled with nothing reported", s.lunches(a), s.lastError(a), s.notices(s.alice.id))
	}
	if next := s.onlyJob(a); next.State != schedule.StatePending || !next.RunAt.Equal(monday.Add(24*time.Hour)) {
		t.Fatalf("job = %+v, want the next day planned", next)
	}
}

func (s *sched) syncSchedules(a App, runner int64) error {
	s.e.t.Helper()
	ctx := context.Background()
	tx, err := s.e.db.BeginTx(ctx, nil)
	if err != nil {
		s.e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.e.s.syncSchedules(ctx, tx, a.ID, runner, false); err != nil {
		return err
	}
	return tx.Commit()
}

func TestPlanningASuspendedWorkspacesScheduleNeitherMakesNorCancelsItsJob(t *testing.T) {
	s := newSched(t)
	a := s.create(s.alice, s.shared, s.definition())
	before := s.mustJob(a, s.alice.id)
	s.exec(`UPDATE workspaces SET is_setup = 0 WHERE id = (SELECT workspace_id FROM spaces WHERE id = ?)`, s.shared.ID)
	s.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT w.id, w.created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces w JOIN spaces sp ON sp.workspace_id = w.id WHERE sp.id = ?`, s.shared.ID)
	if err := s.syncSchedules(a, s.alice.id); err != nil {
		t.Fatal(err)
	}
	if after := s.mustJob(a, s.alice.id); after.ID != before.ID || after.Revision != before.Revision {
		t.Fatalf("the job was replaced: %+v then %+v", before, after)
	}
	s.exec(`DELETE FROM scheduled_jobs`)
	if err := s.syncSchedules(a, s.alice.id); err != nil {
		t.Fatal(err)
	}
	s.noJob(a, s.alice.id)
	s.exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z'`)
	if err := s.syncSchedules(a, s.alice.id); err != nil {
		t.Fatal(err)
	}
	s.mustJob(a, s.alice.id)
}

func TestAppSchedulesStillRepeatAfterDowntimeAcrossDaylightSaving(t *testing.T) {
	s := newSched(t)
	s.at(time.Date(2027, 3, 13, 20, 0, 0, 0, time.UTC))
	d := s.definition()
	sc := d.Schedules[lunch]
	sc.Calendar = schedule.Calendar{At: "02:30", Zone: "America/New_York"}
	d.Schedules[lunch] = sc
	a := s.create(s.alice, s.shared, d)
	if got := s.mustJob(a, s.alice.id).RunAt; !got.Equal(time.Date(2027, 3, 14, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("first valid minute: %s", got)
	}
	s.at(time.Date(2027, 3, 16, 12, 0, 0, 0, time.UTC))
	s.runDue()
	if got := s.mustJob(a, s.alice.id).RunAt; !got.Equal(time.Date(2027, 3, 17, 6, 30, 0, 0, time.UTC)) || s.lunches(a) != 1 {
		t.Fatalf("after downtime: next %s, records %d", got, s.lunches(a))
	}
}
