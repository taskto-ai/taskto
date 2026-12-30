package routines

import (
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
)

func onceInput(date, at, zone string) Input {
	in := input("Report")
	in.Calendar = schedule.Calendar{At: at, Zone: zone}
	in.OnceOn = date
	return in
}

func (w *runWorld) dated(in Input) Routine {
	w.t.Helper()
	r, err := w.svc.Create(w.t.Context(), w.ws, w.ann, in)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *runWorld) ended(r Routine) Routine {
	w.t.Helper()
	got, err := w.svc.Get(w.t.Context(), w.ws, w.ann, r.ID)
	if err != nil || !got.Ended || got.PausedAt == nil || got.NextRunAt != nil {
		w.t.Fatalf("want an ended schedule, got %+v, %v", got, err)
	}
	w.noRunJob(r, w.ann)
	return got
}

func (w *runWorld) settle(status string) {
	w.t.Helper()
	w.st.outcome = conversations.Outcome{Settled: true, Status: status}
	w.now = w.now.Add(pollEvery)
	w.runDue()
}

func TestOnceUsesFirstValidMinuteAndFirstRepeatedTime(t *testing.T) {
	for _, tc := range []struct{ date, at, want string }{
		{"2027-03-14", "02:30", "2027-03-14T07:00:00Z"},
		{"2027-11-07", "01:30", "2027-11-07T05:30:00Z"},
	} {
		t.Run(tc.date, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.dated(onceInput(tc.date, tc.at, "America/New_York"))
			job := w.runJob(r, w.ann)
			if runAt(job) != tc.want || r.NextRunAt == nil || *r.NextRunAt != job.RunAt.Format(timeFormat) {
				t.Fatalf("got %v and %v, want %s", job, r.NextRunAt, tc.want)
			}
			w.at(tc.want)
			w.runDue()
			w.settle("done")
			w.ended(r)
			w.now = job.RunAt.Add(time.Hour)
			w.runDue()
			if w.st.submitted != 1 || w.onlyRun(r.ID).state != RunDone {
				t.Fatal("the one-time turn did not run exactly once")
			}
		})
	}
}

func TestOnceCatchesUpAfterDowntimeAndManualRunDoesNotRearmIt(t *testing.T) {
	w := newRunWorld(t)
	r := w.dated(onceInput("2026-12-04", "09:00", "UTC"))
	w.at("2026-12-06T11:20:00Z")
	w.restarted()
	w.runDue()
	if w.onlyRun(r.ID).state != RunRunning {
		t.Fatal("missed one-time turn was lost")
	}
	w.noRunJob(r, w.ann)
	w.restarted()
	w.settle("done")
	ended := w.ended(r)
	if ended.Version != r.Version+1 || ended.LastRun.State != RunDone || w.st.submitted != 1 {
		t.Fatalf("after a second restart: %+v, submitted %d", ended, w.st.submitted)
	}
	w.restarted()
	if _, err := w.svc.RunNow(t.Context(), w.ws, w.ann, r.ID); err != nil {
		t.Fatal(err)
	}
	w.runDue()
	w.settle("done")
	w.now = w.now.Add(48 * time.Hour)
	w.runDue()
	if got := w.ended(r); got.Version != ended.Version || w.runCount(r.ID) != 2 || w.st.submitted != 2 {
		t.Fatalf("manual run changed the schedule: %+v", got)
	}
}

func TestEndDateIncludesTheLocalDayAndStopsEvenOnFailure(t *testing.T) {
	w := newRunWorld(t)
	w.at("2026-12-02T05:50:00Z")
	in := input("Hourly")
	in.Calendar = schedule.Calendar{EveryMin: 60, Zone: "America/Los_Angeles"}
	in.EndDate = "2026-12-01"
	r := w.dated(in)
	w.at("2026-12-02T06:00:00Z")
	w.runDue()
	w.settle("done")
	if got := runAt(w.runJob(r, w.ann)); got != "2026-12-02T07:00:00Z" {
		t.Fatal(got)
	}
	w.at("2026-12-02T07:00:00Z")
	w.runDue()
	w.settle("failed")
	got := w.ended(r)
	if got.LastRun.State != RunFailed || w.runCount(r.ID) != 2 || w.notices(notifications.KindRoutineFailed) != 1 {
		t.Fatalf("final failure: %+v", got)
	}
	w.restarted()
	w.now = w.now.Add(24 * time.Hour)
	w.runDue()
	w.ended(r)
}

func TestDowntimePastTheEndDateSkipsTheTurnAndCheck(t *testing.T) {
	w := newRunWorld(t)
	in := input("Only today")
	in.Precheck, in.EndDate = "check", "2026-12-01"
	check := &fakeChecker{}
	w.svc.SetChecker(check)
	r := w.dated(in)
	w.at("2026-12-02T03:00:00Z")
	w.restarted()
	w.runDue()
	w.ended(r)
	if w.runCount(r.ID) != 0 || len(check.calls) != 0 {
		t.Fatal("started work after the inclusive local end date")
	}
}

func TestExpiredRoutineNeedsAFutureDateToEnable(t *testing.T) {
	for _, once := range []bool{true, false} {
		w := newRunWorld(t)
		in := input("Ended")
		in.EndDate = "2026-12-01"
		if once {
			in = onceInput(in.EndDate, "08:00", "UTC")
		}
		r, err := w.svc.CreatePaused(t.Context(), w.ws, w.ann, in)
		if err != nil {
			t.Fatal(err)
		}
		w.at("2026-12-02T13:00:00Z")
		paused := false
		if _, err := w.svc.Update(t.Context(), w.ws, w.ann, r.ID, Patch{Paused: &paused}); !errors.Is(err, ErrEnded) {
			t.Fatalf("owner resume: %v", err)
		}
		if _, err := w.svc.SetEnabled(t.Context(), w.ws, w.ann, r.ID, true); !errors.Is(err, ErrEnded) {
			t.Fatalf("admin enable: %v", err)
		}
		if got := w.ended(r); got.Version != r.Version {
			t.Fatal("a refused resume changed the routine")
		}
		future := "2026-12-04"
		p := Patch{Paused: &paused}
		if once {
			p.OnceOn = &future
		} else {
			p.EndDate = &future
		}
		if got, err := w.svc.Update(t.Context(), w.ws, w.ann, r.ID, p); err != nil || got.Ended || got.PausedAt != nil || got.NextRunAt == nil {
			t.Fatalf("rescheduled: %+v, %v", got, err)
		}
		w.runJob(r, w.ann)
	}
}

func TestFinalRunCannotPauseAReplacementSchedule(t *testing.T) {
	w := newRunWorld(t)
	r := w.dated(onceInput("2026-12-01", "08:00", "UTC"))
	w.at("2026-12-01T08:00:00Z")
	w.runDue()
	moved := "2026-12-03"
	if _, err := w.svc.Update(t.Context(), w.ws, w.ann, r.ID, Patch{OnceOn: &moved}); err != nil {
		t.Fatal(err)
	}
	w.settle("done")
	if got := runAt(w.runJob(r, w.ann)); got != "2026-12-03T08:00:00Z" {
		t.Fatal(got)
	}
	w.at("2026-12-03T08:00:00Z")
	w.st.startErr = conversations.ErrRuntimeOff
	w.runDue()
	if got := w.ended(r); got.LastRun.State != RunFailed || w.runCount(r.ID) != 2 {
		t.Fatalf("failure to start: %+v", got)
	}
}

func TestAQuietOneTimeCheckStillEndsTheSchedule(t *testing.T) {
	w := newRunWorld(t)
	in := onceInput("2026-12-01", "08:00", "UTC")
	in.Precheck = "check"
	w.svc.SetChecker(&fakeChecker{result: CheckResult{Exit: NothingNewExit}})
	r := w.dated(in)
	w.at("2026-12-01T08:00:00Z")
	w.runDue()
	if got := w.ended(r); got.LastCheck.State != CheckNothingNew || got.LastRun != nil {
		t.Fatalf("quiet check: %+v", got)
	}
}

func TestRoutineDatesMustBeValidUnambiguousAndHaveAFutureRun(t *testing.T) {
	w := newRunWorld(t)
	in := onceInput("2026-12-01", "08:00", "UTC")
	for _, change := range []func(*Input){
		func(in *Input) { in.OnceOn = "2027-02-29" },
		func(in *Input) { in.Calendar.Days = []string{"mon"} },
		func(in *Input) { in.Calendar.At = ""; in.Calendar.EveryMin = 60 },
		func(in *Input) { in.EndDate = in.OnceOn },
		func(in *Input) { in.OnceOn = ""; in.EndDate = "2026-2-1" },
	} {
		bad := in
		change(&bad)
		if _, err := w.svc.Create(t.Context(), w.ws, w.ann, bad); !errors.Is(err, ErrCalendar) {
			t.Errorf("got %v for %+v", err, bad)
		}
	}
	w.at("2026-12-01T08:00:00Z")
	for _, date := range []Input{in, {Title: in.Title, Prompt: in.Prompt, Notify: in.Notify, Calendar: in.Calendar, EndDate: in.OnceOn}} {
		if _, err := w.svc.CreatePaused(t.Context(), w.ws, w.ann, date); !errors.Is(err, ErrEnded) {
			t.Fatalf("past proposal: %v", err)
		}
	}
	if w.scalar("SELECT count(*) FROM routines") != 0 {
		t.Fatal("invalid routine persisted")
	}
}

func TestFinalTurnRetriesBeforeTheRoutineTurnsOff(t *testing.T) {
	w := newRunWorld(t)
	r := w.dated(onceInput("2026-12-01", "08:00", "UTC"))
	w.at("2026-12-01T08:00:00Z")
	w.st.startErr = conversations.ErrRuntimeDown
	w.runDue()
	got, err := w.svc.Get(t.Context(), w.ws, w.ann, r.ID)
	if err != nil || got.PausedAt != nil || got.NextRunAt != nil || got.LastRun.State != RunStarting {
		t.Fatalf("waiting for runtime: %+v, %v", got, err)
	}
	w.st.startErr = nil
	w.now = w.now.Add(recoverAfter)
	w.restarted()
	w.runDue()
	w.settle("done")
	if got := w.ended(r); got.LastRun.State != RunDone || w.runCount(r.ID) != 1 || w.st.submitted != 1 {
		t.Fatalf("after runtime returned: %+v", got)
	}
}
