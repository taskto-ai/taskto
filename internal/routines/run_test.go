package routines

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/schedule"
)

type fakeStarter struct {
	w *runWorld

	mu        sync.Mutex
	starts    []conversations.Start
	made      map[string]conversations.Started
	submitted int
	agents    int64
	startErr  error
	slots     *instancelimits.Counter
	off       bool
	onStart   func(conversations.Start)
	cancel    context.CancelFunc

	afterCreate func(conversations.Start)
	lostReply   bool

	crashBeforeStart bool
	crashAfterStart  bool

	afterStart func()

	outcome    conversations.Outcome
	outcomeErr error
	onOutcome  func()
	outcomes   []conversations.Ref
	stops      []conversations.Ref
	stopErr    error

	goOns      []conversations.GoOn
	goOnErr    error
	beforeGoOn func()
	leaves     string
}

func (w *runWorld) linkedConversation(key string) int64 {
	var id int64
	if err := w.db.QueryRow(`SELECT id FROM conversations WHERE origin = ?`, key).Scan(&id); err != nil {
		return 0
	}
	return id
}

func (f *fakeStarter) RuntimeOff() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.off
}

func (f *fakeStarter) guarded(ctx context.Context, st conversations.Start) error {
	if st.Guard == nil {
		return nil
	}
	tx, err := f.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := st.Guard(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (f *fakeStarter) Start(ctx context.Context, st conversations.Start) (conversations.Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, st)
	if f.onStart != nil {
		f.onStart(st)
	}
	if f.crashBeforeStart && f.cancel != nil {
		f.cancel()
		return conversations.Started{}, ctx.Err()
	}
	if f.startErr != nil {
		return conversations.Started{}, f.startErr
	}
	got, ok := f.made[st.Origin.Key]
	if !ok {
		if err := f.guarded(ctx, st); err != nil {
			return conversations.Started{}, err
		}
		if f.slots != nil {
			release, err := f.slots.Acquire()
			if err != nil {
				return conversations.Started{}, fmt.Errorf("reserving the turn: %w", err)
			}
			defer release()
		}
		id := f.w.linkedConversation(st.Origin.Key)
		if id == 0 {
			f.agents++
			id = f.w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_routine_id)
				VALUES (?, ?, ?, ?, ?, 'routine', ?) RETURNING id`, st.Workspace, st.User, f.agents, st.Title, st.Origin.Key, st.Origin.RoutineID)
		}
		got = conversations.Started{}
		got.Conversation.ID = id
		if f.afterCreate != nil {
			f.afterCreate(st)
		}
	}
	if err := f.guarded(ctx, st); err != nil {
		return conversations.Started{}, err
	}
	if !ok {
		f.submitted++
		got.Submission = int64(100 + f.submitted)
		f.made[st.Origin.Key] = got
		f.w.exec(`UPDATE conversations SET origin_submission = ? WHERE id = ?`, got.Submission, got.Conversation.ID)
		if f.lostReply {
			f.lostReply = false
			return conversations.Started{}, conversations.ErrRuntimeDown
		}
		if f.crashAfterStart && f.cancel != nil {
			f.cancel()
		}
	}
	if f.afterStart != nil {
		f.afterStart()
	}
	return got, nil
}

func (f *fakeStarter) Outcome(_ context.Context, ref conversations.Ref, _ int64, _ time.Duration) (conversations.Outcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes = append(f.outcomes, ref)
	if f.onOutcome != nil {
		f.onOutcome()
	}
	return f.outcome, f.outcomeErr
}

func (f *fakeStarter) GoOn(ctx context.Context, g conversations.GoOn) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.beforeGoOn != nil {
		f.beforeGoOn()
	}
	if f.goOnErr != nil {
		return f.goOnErr
	}
	tx, err := f.w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	id := fmt.Sprintf("%032x", len(f.goOns)+1)
	at := f.w.now.UnixMilli()
	if _, err := tx.ExecContext(ctx, `INSERT INTO continue_attempts (id, conversation_id, after_entry, expect_revision, provider, model_id, admit_by, created_at, wait_count)
		VALUES (?, ?, 1, 1, ?, ?, ?, ?, ?)`, id, g.Conversation, g.Model.Provider, g.Model.ModelID, at, at, g.Wait); err != nil {
		return err
	}
	if err := g.Guard(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	f.goOns = append(f.goOns, g)
	switch f.leaves {
	case "pending":
	case "refused", "lost":
		f.w.exec(`UPDATE continue_attempts SET state = ?, ended_at = ? WHERE id = ?`, f.leaves, at, id)
		return conversations.ErrRuntimeDown
	default:
		f.w.exec(`UPDATE continue_attempts SET state = 'admitted', submission_id = ? WHERE id = ?`, 200+len(f.goOns), id)
	}
	return nil
}

func (f *fakeStarter) Stop(_ context.Context, ref conversations.Ref) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, ref)
	return f.stopErr
}

type runWorld struct {
	*world
	sch *schedule.Service
	st  *fakeStarter

	beforeRun, beforeFinish func()
}

func newRunWorld(t *testing.T) *runWorld {
	t.Helper()
	w := newWorld(t)
	sch := schedule.New(w.db, access.New(w.db, nil), schedule.Options{Clock: func() time.Time { return w.now }})
	rw := &runWorld{world: w, sch: sch}
	w.svc.sch = sch
	for kind, handler := range map[schedule.Kind]func(context.Context, schedule.Job) error{KindRun: w.svc.run, KindFinish: w.svc.finish} {
		if err := sch.Register(kind, func(ctx context.Context, job schedule.Job) error {
			if hook := map[schedule.Kind]func(){KindRun: rw.beforeRun, KindFinish: rw.beforeFinish}[kind]; hook != nil {
				hook()
			}
			return handler(ctx, job)
		}); err != nil {
			t.Fatal(err)
		}
	}
	rw.st = &fakeStarter{w: rw, made: map[string]conversations.Started{}}
	w.svc.SetConversations(rw.st)
	rw.offer(rw.workspaceChoice("big"))
	return rw
}

func (w *runWorld) runDue() { w.sch.RunDue(context.Background()) }

func (w *runWorld) runDueCrashing() {
	ctx, cancel := context.WithCancel(context.Background())
	w.st.cancel = cancel
	w.sch.RunDue(ctx)
	cancel()
	w.st.cancel = nil
	w.st.crashBeforeStart, w.st.crashAfterStart = false, false
}

func (w *runWorld) at(value string) {
	w.t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		w.t.Fatal(err)
	}
	w.now = at
}

func (w *runWorld) job(kind schedule.Kind, user int64, key string) (schedule.Job, error) {
	return w.sch.Find(context.Background(), w.db, user, kind, key)
}

func (w *runWorld) runJob(r Routine, user int64) schedule.Job {
	w.t.Helper()
	j, err := w.job(KindRun, user, runKey(r.ID))
	if err != nil {
		w.t.Fatalf("run job of routine %d: %v", r.ID, err)
	}
	return j
}

func (w *runWorld) noRunJob(r Routine, user int64) {
	w.t.Helper()
	if j, err := w.job(KindRun, user, runKey(r.ID)); !errors.Is(err, schedule.ErrNotFound) {
		w.t.Fatalf("a run job of routine %d is there: %+v, %v", r.ID, j, err)
	}
}

func (w *runWorld) countJobs(kind schedule.Kind) int64 {
	return w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(kind))
}

func (w *runWorld) runCount(routine int64) int64 {
	return w.scalar(`SELECT count(*) FROM routine_runs WHERE routine_id = ?`, routine)
}

type runInfo struct {
	id           int64
	state, code  string
	conversation *int64
	finished     *string
}

func (w *runWorld) runs(routine int64) []runInfo {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT id, state, error_code, conversation_id, finished_at FROM routine_runs WHERE routine_id = ? ORDER BY id`, routine)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []runInfo
	for rows.Next() {
		var r runInfo
		if err := rows.Scan(&r.id, &r.state, &r.code, &r.conversation, &r.finished); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (w *runWorld) onlyRun(routine int64) runInfo {
	w.t.Helper()
	all := w.runs(routine)
	if len(all) != 1 {
		w.t.Fatalf("routine %d has %d runs, want 1: %+v", routine, len(all), all)
	}
	return all[0]
}

func runAt(j schedule.Job) string { return j.RunAt.UTC().Format("2006-01-02T15:04:05Z") }

const firstDue = "2026-12-01T11:00:05Z"

func TestCreatingARoutineArmsOneRunJobWithIdsOnly(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Morning")
	j := w.runJob(r, w.ann)
	if runAt(j) != "2026-12-01T11:00:00Z" || j.State != schedule.StatePending || j.WorkspaceID != w.ws || j.SpaceID != 0 {
		t.Fatalf("run job = %+v", j)
	}
	if want := `{"routine":` + itoa(r.ID) + `}`; string(j.Payload) != want {
		t.Fatalf("payload = %s, want %s", j.Payload, want)
	}
	if n := w.countJobs(KindRun); n != 1 {
		t.Fatalf("%d run jobs", n)
	}
}

func TestAChangeThatRollsBackLeavesNoJob(t *testing.T) {
	w := newRunWorld(t)
	for i := 0; i < MaxPerPerson; i++ {
		w.create(w.ann, "R"+itoa(int64(i)))
	}
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, input("one too many")); code(err) != apierr.CodeRoutineLimit {
		t.Fatalf("err = %v", err)
	}
	if n := w.countJobs(KindRun); n != MaxPerPerson {
		t.Fatalf("%d run jobs for %d routines", n, MaxPerPerson)
	}
	w.exec(`CREATE TRIGGER fail_arm BEFORE UPDATE ON scheduled_jobs BEGIN SELECT RAISE(ABORT, 'no'); END`)
	r := w.scalar(`SELECT min(id) FROM routines`)
	cal := schedule.Calendar{Days: []string{"sat"}, At: "09:00", Zone: "UTC"}
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r, Patch{Calendar: &cal}); err == nil {
		t.Fatal("the change was accepted although its job could not be moved")
	}
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, r)
	if err != nil || len(got.Calendar.Days) != 5 {
		t.Fatalf("the routine changed although its job did not: %+v, %v", got.Calendar, err)
	}
}

func TestPausingResumingChangingTheCalendarAndDeletingMoveTheJobInTheSameChange(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Moving")
	first := w.runJob(r, w.ann)
	yes, no := true, false
	ctx := context.Background()

	title := "Renamed"
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if again := w.runJob(r, w.ann); again.Revision != first.Revision {
		t.Fatalf("a rename re-armed the job: revision %d -> %d", first.Revision, again.Revision)
	}

	cal := schedule.Calendar{Days: []string{"wed"}, At: "09:30", Zone: "UTC"}
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Calendar: &cal}); err != nil {
		t.Fatal(err)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T09:30:00Z" || j.Revision == first.Revision {
		t.Fatalf("after a calendar change: %+v", j)
	}

	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	w.noRunJob(r, w.ann)

	w.at("2026-12-05T10:00:00Z")
	if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no}); err != nil {
		t.Fatal(err)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-09T09:30:00Z" {
		t.Fatalf("after resuming: %+v", j)
	}

	if err := w.svc.Delete(ctx, w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.noRunJob(r, w.ann)
}

func TestAnotherPersonCannotMoveOrCancelARoutinesJob(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Private")
	before := w.runJob(r, w.ann)
	yes := true
	cal := schedule.Calendar{Days: []string{"sat"}, At: "09:00", Zone: "UTC"}
	for _, err := range []error{
		w.svc.Delete(context.Background(), w.ws, w.bob, r.ID),
		func() error {
			_, err := w.svc.Update(context.Background(), w.ws, w.bob, r.ID, Patch{Paused: &yes, Calendar: &cal})
			return err
		}(),
	} {
		if code(err) != apierr.CodeRoutineNotFound {
			t.Fatalf("err = %v", err)
		}
	}
	if after := w.runJob(r, w.ann); after.Revision != before.Revision || !after.RunAt.Equal(before.RunAt) {
		t.Fatalf("the job moved: %+v -> %+v", before, after)
	}
}

func TestARunStartsOneConversationAsTheOwnerAndSchedulesTheNextOccurrence(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Daily")
	other := w.create(w.bob, "Bob's")
	w.at(firstDue)
	w.runDue()

	if len(w.st.starts) != 2 {
		t.Fatalf("starts = %d, want one per routine", len(w.st.starts))
	}
	for _, st := range w.st.starts {
		owner := w.ann
		if st.Origin.RoutineID == other.ID {
			owner = w.bob
		}
		run := w.onlyRun(st.Origin.RoutineID)
		if st.User != owner || st.Workspace != w.ws || st.Origin.Kind != "routine" || st.Origin.Key != "routine-run:"+itoa(run.id) || !st.Tools {
			t.Fatalf("start = %+v", st)
		}
	}
	first := w.st.starts[0]
	if first.Prompt != r.Prompt || first.Title != "Daily · 2026-12-01" {
		t.Fatalf("start = %+v", first)
	}
	run := w.onlyRun(r.ID)
	if run.state != RunRunning || run.conversation == nil || run.finished != nil {
		t.Fatalf("run = %+v", run)
	}
	finish, err := w.job(KindFinish, w.ann, finishKey(run.id))
	if err != nil || runAt(finish) != "2026-12-01T11:00:35Z" || string(finish.Payload) != `{"run":`+itoa(run.id)+`}` {
		t.Fatalf("finish job = %+v, %v", finish, err)
	}
	next := w.runJob(r, w.ann)
	if runAt(next) != "2026-12-02T11:00:00Z" || next.State != schedule.StatePending {
		t.Fatalf("next run job = %+v", next)
	}
	if n := w.countJobs(KindRun); n != 2 {
		t.Fatalf("%d run jobs, want one per routine", n)
	}

	w.runDue()
	if len(w.st.starts) != 2 || w.runCount(r.ID) != 1 {
		t.Fatalf("a second pass at the same time started again: %d starts", len(w.st.starts))
	}
}

func TestARunTitleFitsTheConversationTitleLimit(t *testing.T) {
	w := newRunWorld(t)
	in := input(strings.Repeat("é", MaxTitle))
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, in); err != nil {
		t.Fatal(err)
	}
	w.at(firstDue)
	w.runDue()
	got := w.st.starts[0].Title
	if n := len([]rune(got)); n > 200 || !strings.HasSuffix(got, " · 2026-12-01") {
		t.Fatalf("title = %q (%d characters)", got, n)
	}
}

func TestACrashAfterStartMakesNoSecondConversationOrSubmission(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Crashy")
	w.at(firstDue)
	w.st.crashAfterStart = true
	w.runDueCrashing()
	if run := w.onlyRun(r.ID); run.state != RunStarting || run.conversation != nil {
		t.Fatalf("after the crash: %+v", run)
	}

	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunRunning || run.conversation == nil {
		t.Fatalf("after the retry: %+v", run)
	}
	if len(w.st.starts) != 2 || w.st.submitted != 1 || len(w.st.made) != 1 {
		t.Fatalf("starts=%d submitted=%d conversations=%d", len(w.st.starts), w.st.submitted, len(w.st.made))
	}
	if w.st.starts[0].Origin.Key != w.st.starts[1].Origin.Key {
		t.Fatalf("the retry used another origin key: %q, %q", w.st.starts[0].Origin.Key, w.st.starts[1].Origin.Key)
	}
	if n := w.countJobs(KindRun); n != 1 {
		t.Fatalf("%d run jobs", n)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next run job = %+v", j)
	}
	if _, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil {
		t.Fatalf("no finish job after the retry: %v", err)
	}
}

func TestACrashBeforeStartReusesTheRunRow(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Crashy")
	w.at(firstDue)
	w.st.crashBeforeStart = true
	w.runDueCrashing()
	if run := w.onlyRun(r.ID); run.state != RunStarting {
		t.Fatalf("after the crash: %+v", run)
	}
	if w.st.submitted != 0 {
		t.Fatal("something was submitted")
	}

	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunRunning || w.st.submitted != 1 {
		t.Fatalf("after the retry: %+v, submitted %d", run, w.st.submitted)
	}
}

func TestEachOccurrenceIsItsOwnRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Daily")
	w.at(firstDue)
	w.runDue()
	w.at("2026-12-02T11:00:05Z")
	w.runDue()
	runs := w.runs(r.ID)
	if len(runs) != 2 || runs[0].conversation == nil || runs[1].conversation == nil || *runs[0].conversation == *runs[1].conversation {
		t.Fatalf("runs = %+v", runs)
	}
	if w.st.submitted != 2 {
		t.Fatalf("submitted = %d", w.st.submitted)
	}
}

func TestARoutineDueDaysLateRunsOnceAndSchedulesAfterNow(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Late")
	w.at("2026-12-04T15:00:00Z")
	w.runDue()
	if w.runCount(r.ID) != 1 || w.st.submitted != 1 {
		t.Fatalf("runs=%d submitted=%d", w.runCount(r.ID), w.st.submitted)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-07T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
}

func TestAPausedOrDeletedRoutineDoesNothingWhenItsJobFires(t *testing.T) {
	w := newRunWorld(t)
	paused := w.create(w.ann, "Paused")
	gone := w.create(w.ann, "Gone")
	w.exec(`UPDATE routines SET paused_at = '2026-12-01T06:00:00.000Z' WHERE id = ?`, paused.ID)
	w.exec(`DELETE FROM routines WHERE id = ?`, gone.ID)
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.countJobs(KindRun) != 2 {
		t.Fatalf("starts = %d, run jobs = %d", len(w.st.starts), w.countJobs(KindRun))
	}
	for _, r := range []Routine{paused, gone} {
		if j := w.runJob(r, w.ann); j.State != schedule.StateDone {
			t.Fatalf("job of %d = %+v, want it done with no next occurrence", r.ID, j)
		}
		if w.runCount(r.ID) != 0 {
			t.Fatalf("a run of %d was recorded", r.ID)
		}
	}
}

func TestADisabledOwnerStartsNothingAndRunsOnceWhenEnabledAgain(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Held")
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T06:00:00.000Z' WHERE id = ?`, w.ann)
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.runCount(r.ID) != 0 {
		t.Fatalf("a disabled owner's routine ran: %d starts", len(w.st.starts))
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.ann)
	w.at("2026-12-01T11:03:00Z")
	w.runDue()
	if w.runCount(r.ID) != 1 || w.st.submitted != 1 {
		t.Fatalf("runs = %d, submitted = %d", w.runCount(r.ID), w.st.submitted)
	}
}

func TestARemovedMembersJobsAreGoneAndNothingRuns(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.bob, "Bob's")
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	w.noRunJob(r, w.bob)
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 {
		t.Fatalf("a removed member's routine started %d turns", len(w.st.starts))
	}
}

func TestAStartThatFindsTheOwnerRemovedEndsTheJobAndDisabledHoldsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		state string
	}{
		"not a member": {conversations.ErrNotMember, schedule.StateFailed},
		"disabled":     {access.ErrDisabled, schedule.StatePending},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Refused")
			w.st.startErr = tc.err
			w.at(firstDue)
			w.runDue()
			if j := w.runJob(r, w.ann); j.State != tc.state {
				t.Fatalf("job = %+v, want %s", j, tc.state)
			}
		})
	}
}

func TestAStartFailureIsARecordedFailedRunAndTheScheduleGoesOn(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want apierr.Code
	}{
		"model":           {conversations.ErrModelUnknown, apierr.CodeRoutineModelUnknown},
		"anything else":   {errors.New("boom"), apierr.CodeRoutineStartFailed},
		"origin conflict": {conversations.ErrOrigin, apierr.CodeRoutineStartFailed},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Failing")
			w.st.startErr = tc.err
			w.at(firstDue)
			w.runDue()
			run := w.onlyRun(r.ID)
			if run.state != RunFailed || apierr.Code(run.code) != tc.want || run.finished == nil || run.conversation != nil {
				t.Fatalf("run = %+v, want %s", run, tc.want)
			}
			if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
				t.Fatalf("next = %+v", j)
			}
			if n := w.countJobs(KindFinish); n != 0 {
				t.Fatalf("%d finish jobs for a run that never started", n)
			}
		})
	}
}

func TestAnAgentThatDoesNotAnswerKeepsTheRunStartingAndItFailsOnlyAfterTheLimit(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Waiting")
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunStarting || run.finished != nil {
		t.Fatalf("run = %+v", run)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
	w.at("2026-12-01T11:10:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunStarting {
		t.Fatalf("run = %+v", got)
	}
	w.st.startErr = nil
	w.at("2026-12-01T11:10:30Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
}

func TestAnAgentThatNeverAnswersFailsTheRunAsUnavailableAtTheLimit(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Never")
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	w.at("2026-12-01T11:31:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineAgentUnavailable) || got.finished == nil {
		t.Fatalf("run = %+v", got)
	}
}

func TestWithNoAgentAtAllARunFailsAsUnavailableAndTheScheduleGoesOn(t *testing.T) {
	w := newRunWorld(t)
	w.svc.SetConversations(nil)
	r := w.create(w.ann, "No agent")
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineAgentUnavailable) {
		t.Fatalf("run = %+v", run)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
}

func TestACLIModelThatGotIntoTheTableIsRefusedWhenTheRunStarts(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "CLI")
	w.exec(`UPDATE routines SET provider = 'cli-claude', model_id = 'x' WHERE id = ?`, r.ID)
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 {
		t.Fatalf("a CLI model was started: %+v", w.st.starts)
	}
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineModelCLI) {
		t.Fatalf("run = %+v", run)
	}
}

func TestAChangeDuringTheRunWinsOverTheHandlersNextOccurrence(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Contested")
	cal := schedule.Calendar{Days: []string{"sat"}, At: "09:00", Zone: "UTC"}
	w.st.onStart = func(conversations.Start) {
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Calendar: &cal}); err != nil {
			t.Error(err)
		}
	}
	w.at(firstDue)
	w.runDue()
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-05T09:00:00Z" || j.State != schedule.StatePending {
		t.Fatalf("job = %+v, want the one the change made", j)
	}
	if n := w.countJobs(KindRun); n != 1 {
		t.Fatalf("%d run jobs", n)
	}
	if w.runCount(r.ID) != 0 || w.st.submitted != 0 || w.countJobs(KindFinish) != 0 {
		t.Fatalf("the occurrence the change replaced ran: runs=%d submitted=%d", w.runCount(r.ID), w.st.submitted)
	}
}

func TestAPauseDuringTheRunLeavesNoNextOccurrence(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Paused meanwhile")
	yes := true
	w.st.onStart = func(conversations.Start) {
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Paused: &yes}); err != nil {
			t.Error(err)
		}
	}
	w.at(firstDue)
	w.runDue()
	w.noRunJob(r, w.ann)
	if w.runCount(r.ID) != 0 || w.st.submitted != 0 {
		t.Fatalf("a paused routine's occurrence ran: runs=%d submitted=%d", w.runCount(r.ID), w.st.submitted)
	}
}

func (w *runWorld) startedRun(r Routine) runInfo {
	w.t.Helper()
	w.at(firstDue)
	w.runDue()
	all := w.runs(r.ID)
	run := all[len(all)-1]
	if run.state != RunRunning || run.conversation == nil {
		w.t.Fatalf("run = %+v", run)
	}
	return run
}

func TestTheFinishJobPollsUntilTheTurnSettlesThenEndsTheRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Polling")
	run := w.startedRun(r)

	w.at("2026-12-01T11:00:40Z")
	w.runDue()
	job, err := w.job(KindFinish, w.ann, finishKey(run.id))
	if err != nil || job.State != schedule.StatePending || runAt(job) != "2026-12-01T11:01:10Z" {
		t.Fatalf("finish job after an unsettled poll = %+v, %v", job, err)
	}
	if got := w.onlyRun(r.ID); got.state != RunRunning {
		t.Fatalf("run = %+v", got)
	}

	w.st.outcomeErr = errors.New("runtime hiccup")
	w.at("2026-12-01T11:01:15Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning {
		t.Fatalf("a failed poll ended the run: %+v", got)
	}

	w.st.outcomeErr = nil
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Reply: "x"}
	w.at("2026-12-01T11:01:50Z")
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunDone || got.code != "" || got.finished == nil {
		t.Fatalf("run = %+v", got)
	}
	ref := w.st.outcomes[len(w.st.outcomes)-1]
	if ref.User != w.ann || ref.Workspace != w.ws || ref.OriginKey != "routine-run:"+itoa(run.id) || ref.Conversation != *run.conversation {
		t.Fatalf("outcome ref = %+v", ref)
	}
	if len(w.st.stops) != 0 {
		t.Fatal("a finished turn was stopped")
	}
	w.runDue()
	if n := len(w.st.outcomes); n != 3 {
		t.Fatalf("a finished run was polled again: %d outcomes", n)
	}
}

func TestAFailedCodingTurnSayingDoneIsAFailedRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Coding")
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Reply: "done", Result: conversations.TurnFailed}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed {
		t.Fatalf("run = %+v", got)
	}
}

func TestATurnThatSettlesWithAnotherStatusIsAFailedRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Errored")
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "error"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineRunFailed) {
		t.Fatalf("run = %+v", got)
	}
}

func TestATurnThatRunsPastThirtyMinutesIsStoppedAndFailed(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Slow")
	run := w.startedRun(r)

	w.at("2026-12-01T11:30:00Z")
	w.runDue()
	if len(w.st.stops) != 0 || w.onlyRun(r.ID).state != RunRunning {
		t.Fatalf("stopped early: stops=%d run=%+v", len(w.st.stops), w.onlyRun(r.ID))
	}

	w.at("2026-12-01T11:30:40Z")
	w.runDue()
	if len(w.st.stops) != 1 || w.st.stops[0].OriginKey != "routine-run:"+itoa(run.id) || w.st.stops[0].Conversation != *run.conversation {
		t.Fatalf("stops = %+v", w.st.stops)
	}
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineTimedOut) || got.finished == nil {
		t.Fatalf("run = %+v", got)
	}
}

func TestATurnThatSettlesJustAfterTheLimitIsDoneNotTimedOut(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Just in time")
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.at("2026-12-01T11:45:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunDone || len(w.st.stops) != 0 {
		t.Fatalf("run = %+v, stops = %d", got, len(w.st.stops))
	}
}

func TestAFinishedRunIsFinalAndAReplayChangesNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Final")
	run := w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	w.exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = '2026-12-01T11:01:00.000Z' WHERE kind = ?`, string(KindFinish))
	w.st.outcome = conversations.Outcome{Settled: true, Status: "error"}
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunDone || got.code != "" || got.id != run.id {
		t.Fatalf("run = %+v", got)
	}
}

func TestOnlyTheNewestFiftyFinishedRunsAreKept(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Busy")
	for i := 0; i < 55; i++ {
		w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, finished_at) VALUES (?, ?, 'done', '2026-11-01T00:00:00.000Z')`, r.ID, "old-"+itoa(int64(i)))
	}
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if n := w.runCount(r.ID); n != MaxRuns {
		t.Fatalf("%d runs kept, want %d", n, MaxRuns)
	}
	if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE routine_id = ? AND occurrence LIKE 'old-%'`, r.ID); n != MaxRuns-1 {
		t.Fatalf("%d old runs kept, want the newest %d", n, MaxRuns-1)
	}
	if last := w.runs(r.ID); last[len(last)-1].state != RunDone || last[len(last)-1].conversation == nil {
		t.Fatalf("the newest run was pruned: %+v", last[len(last)-1])
	}
}

func TestPruningNeverTakesARunThatIsStillOpen(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Open")
	for i := 0; i < 55; i++ {
		w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, finished_at) VALUES (?, ?, 'done', '2026-11-01T00:00:00.000Z')`, r.ID, "old-"+itoa(int64(i)))
	}
	w.startedRun(r)
	w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'open-one', 'running')`, r.ID)
	w.at("2026-12-01T11:01:00Z")
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.runDue()
	if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE occurrence = 'open-one'`); n != 1 {
		t.Fatal("an open run was pruned")
	}
}

func TestDeletingARoutineCancelsItsJobsAndDoesNotStopTheTurn(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Doomed")
	run := w.startedRun(r)
	if err := w.svc.Delete(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.noRunJob(r, w.ann)
	if _, err := w.job(KindFinish, w.ann, finishKey(run.id)); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("the finish job survived: %v", err)
	}
	if len(w.st.stops) != 0 {
		t.Fatal("deleting the routine stopped its turn")
	}
	if w.runCount(r.ID) != 0 {
		t.Fatal("run rows survived the routine")
	}
	if n := w.scalar(`SELECT count(*) FROM conversations WHERE id = ?`, *run.conversation); n != 1 {
		t.Fatal("the conversation went with the routine")
	}
}

func TestAFinishJobOfADeletedRoutineDoesNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Orphaned")
	w.startedRun(r)
	w.exec(`DELETE FROM routines WHERE id = ?`, r.ID)
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if len(w.st.outcomes) != 0 || len(w.st.stops) != 0 {
		t.Fatalf("outcomes=%d stops=%d", len(w.st.outcomes), len(w.st.stops))
	}
}

func TestReconcileArmsWhatIsMissingAndLeavesWhatIsLive(t *testing.T) {
	w := newRunWorld(t)
	live := w.create(w.ann, "Live")
	missing := w.create(w.ann, "Missing")
	finished := w.create(w.bob, "Finished job")
	paused := w.create(w.ann, "Paused")
	yes := true
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, paused.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM scheduled_jobs WHERE dedupe_key = ?`, runKey(missing.ID))
	w.exec(`UPDATE scheduled_jobs SET state = 'failed' WHERE dedupe_key = ?`, runKey(finished.ID))
	before := w.runJob(live, w.ann)

	if err := w.svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after := w.runJob(live, w.ann); after.Revision != before.Revision || !after.RunAt.Equal(before.RunAt) {
		t.Fatalf("a live job was touched: %+v -> %+v", before, after)
	}
	if j := w.runJob(missing, w.ann); j.State != schedule.StatePending || runAt(j) != "2026-12-01T11:00:00Z" {
		t.Fatalf("missing job = %+v", j)
	}
	if j := w.runJob(finished, w.bob); j.State != schedule.StatePending {
		t.Fatalf("a finished job was not re-armed: %+v", j)
	}
	w.noRunJob(paused, w.ann)
	if n := w.countJobs(KindRun); n != 3 {
		t.Fatalf("%d run jobs", n)
	}
}

func TestReconcileRearmsTheFinishJobOfARunThatWasOpenAtRestart(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Restarted")
	run := w.startedRun(r)
	w.exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindFinish))
	if err := w.svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if j, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil || j.State != schedule.StatePending {
		t.Fatalf("finish job = %+v, %v", j, err)
	}
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunDone {
		t.Fatalf("run = %+v", got)
	}
}

func TestReconcileIsSafeToRepeat(t *testing.T) {
	w := newRunWorld(t)
	w.create(w.ann, "Twice")
	for i := 0; i < 2; i++ {
		if err := w.svc.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := w.countJobs(KindRun); n != 1 {
		t.Fatalf("%d run jobs", n)
	}
}

func TestAnotherWorkspacesMemberNeverReachesARoutineThroughItsJob(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Ann's")
	w.exec(`UPDATE scheduled_jobs SET user_id = ?, workspace_id = ? WHERE dedupe_key = ?`, w.dave, w.other, runKey(r.ID))
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.runCount(r.ID) != 0 {
		t.Fatalf("a job of another workspace's member started %d turns", len(w.st.starts))
	}
}

func TestAReplayOfAnOccurrenceThatAlreadyStartedStartsNothingAgain(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Replayed")
	first := w.runJob(r, w.ann)
	w.startedRun(r)
	w.exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = ?, revision = ? WHERE dedupe_key = ?`,
		first.RunAt.UTC().Format("2006-01-02T15:04:05.000Z"), first.Revision, runKey(r.ID))
	w.runDue()
	if len(w.st.starts) != 1 || w.st.submitted != 1 || w.runCount(r.ID) != 1 {
		t.Fatalf("starts=%d submitted=%d runs=%d", len(w.st.starts), w.st.submitted, w.runCount(r.ID))
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
		t.Fatalf("next = %+v", j)
	}
}

func TestAFinishJobReplayedAfterTheRunEndedAsksTheAgentNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Ended")
	run := w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	asked := len(w.st.outcomes)
	w.exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = '2026-12-01T11:01:00.000Z' WHERE dedupe_key = ?`, finishKey(run.id))
	w.runDue()
	if len(w.st.outcomes) != asked {
		t.Fatalf("a run that ended was asked about again")
	}
}

func TestARunThatEndedWhileTheAgentWasBeingAskedKeepsItsEnd(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Raced")
	run := w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.st.onOutcome = func() {
		w.exec(`UPDATE routine_runs SET state = 'failed', error_code = 'routine_run_failed', finished_at = '2026-12-01T11:00:50.000Z' WHERE id = ?`, run.id)
	}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != "routine_run_failed" {
		t.Fatalf("run = %+v", got)
	}
}

func TestAFinishJobThatWasReplacedWhileItAskedDropsItsResultAndTheNewOneEndsTheRun(t *testing.T) {
	for name, outcome := range map[string]conversations.Outcome{
		"settled":   {Settled: true, Status: "done"},
		"unsettled": {},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Replaced")
			run := w.startedRun(r)
			w.st.outcome = outcome
			w.st.onOutcome = func() {
				j := w.svcFinishJob(run.id, w.now.Add(time.Hour))
				if _, err := w.sch.Reschedule(context.Background(), w.db, j); err != nil {
					t.Error(err)
				}
			}
			w.at("2026-12-01T11:01:00Z")
			w.runDue()
			if got := w.onlyRun(r.ID); got.state != RunRunning {
				t.Fatalf("a replaced job wrote its result: %+v", got)
			}
			if j, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil || runAt(j) != "2026-12-01T12:01:00Z" {
				t.Fatalf("the replacement was moved: %+v, %v", j, err)
			}
			w.st.onOutcome = nil
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
			w.at("2026-12-01T12:02:00Z")
			w.runDue()
			if got := w.onlyRun(r.ID); got.state != RunDone {
				t.Fatalf("run = %+v", got)
			}
		})
	}
}

func (w *runWorld) svcFinishJob(run int64, at time.Time) schedule.Job {
	return w.svc.finishJob(run, w.ann, w.ws, at)
}

func TestAnEditHealsAMissingRunJobButMovesNothingThatIsLive(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Healing")
	w.exec(`DELETE FROM scheduled_jobs`)
	title := "Renamed"
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if j := w.runJob(r, w.ann); j.State != schedule.StatePending {
		t.Fatalf("job = %+v", j)
	}
}

func TestACreateWhoseJobCannotBeMadeMakesNoRoutine(t *testing.T) {
	w := newRunWorld(t)
	w.exec(`CREATE TRIGGER no_jobs BEFORE INSERT ON scheduled_jobs BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, input("Orphan")); err == nil {
		t.Fatal("a routine was made without its job")
	}
	if n := w.scalar(`SELECT count(*) FROM routines`); n != 0 {
		t.Fatalf("%d routines", n)
	}
}

func TestADeleteWhoseJobsCannotBeCancelledDeletesNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Stays")
	w.exec(`CREATE TRIGGER no_cancel BEFORE DELETE ON scheduled_jobs BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if err := w.svc.Delete(context.Background(), w.ws, w.ann, r.ID); err == nil {
		t.Fatal("the routine was deleted")
	}
	if _, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID); err != nil {
		t.Fatalf("the routine is gone: %v", err)
	}
}

func TestAJobWithoutItsIdsFailsForGood(t *testing.T) {
	w := newRunWorld(t)
	for _, kind := range []schedule.Kind{KindRun, KindFinish} {
		if _, err := w.sch.Schedule(context.Background(), w.db, schedule.Job{Kind: kind, UserID: w.ann, WorkspaceID: w.ws, DedupeKey: "bad", RunAt: w.now}); err != nil {
			t.Fatal(err)
		}
		w.runDue()
		if j, err := w.job(kind, w.ann, "bad"); err != nil || j.State != schedule.StateFailed {
			t.Fatalf("%s job = %+v, %v", kind, j, err)
		}
	}
}

func TestAnotherMembersJobInTheSameWorkspaceNeverRunsSomeoneElsesRoutine(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Ann's")
	w.exec(`UPDATE scheduled_jobs SET user_id = ? WHERE dedupe_key = ?`, w.bob, runKey(r.ID))
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.runCount(r.ID) != 0 {
		t.Fatalf("a job of another member started %d turns", len(w.st.starts))
	}
}

func TestAJobOfAnotherWorkspaceNeverRunsARoutineOfThisOne(t *testing.T) {
	w := newRunWorld(t)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, w.ann)
	r := w.create(w.ann, "Ann's")
	w.exec(`UPDATE scheduled_jobs SET workspace_id = ? WHERE dedupe_key = ?`, w.other, runKey(r.ID))
	w.at(firstDue)
	w.runDue()
	if len(w.st.starts) != 0 || w.runCount(r.ID) != 0 {
		t.Fatalf("a job of another workspace started %d turns", len(w.st.starts))
	}
}

func TestRunNotificationModes(t *testing.T) {
	for _, tc := range []struct {
		mode, state string
		requested   bool
		want        string
	}{
		{NotifyAlways, RunDone, false, "routine_finished"},
		{NotifyOnError, RunDone, false, ""},
		{NotifyAgent, RunDone, false, ""},
		{NotifyAgent, RunDone, true, "routine_finished"},
		{NotifyAlways, RunFailed, false, "routine_finished"},
		{NotifyOnError, RunFailed, false, "routine_failed"},
		{NotifyAgent, RunFailed, false, "routine_failed"},
	} {
		t.Run(tc.mode+tc.state+itoa(boolInt(tc.requested)), func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Notice")
			w.exec(`UPDATE routines SET notify = ? WHERE id = ?`, tc.mode, r.ID)
			run := w.scalar(`INSERT INTO routine_runs (routine_id, occurrence, state, notify_requested) VALUES (?, 'notice', 'running', ?) RETURNING id`, r.ID, tc.requested)
			tx, err := w.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := w.svc.close(context.Background(), tx, run, r.ID, tc.state, ""); err != nil {
				t.Fatal(err)
			}
			if err := w.svc.close(context.Background(), tx, run, r.ID, tc.state, ""); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ?`, w.ann)
			if tc.want == "" {
				if n != 0 {
					t.Fatalf("got %d notices", n)
				}
				return
			}
			if n != 1 || w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, w.ann, tc.want) != 1 {
				t.Fatalf("got %d notices, want %s", n, tc.want)
			}
		})
	}
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
